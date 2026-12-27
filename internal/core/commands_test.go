package core_test

import (
	"testing"

	"menshen/internal/testutil"
)

// TestMainBotSkipsGroupCommands 确认主 bot 不注册群命令菜单（/check /ban /white），
// 并清掉已注册的群命令菜单：它不入群，这份菜单只会短暂出现在被拉进的
// 群里，成为一组点不动的命令。
func TestMainBotSkipsGroupCommands(t *testing.T) {
	b, fake, _ := testutil.NewTestMainBotDispatch(t, 777, 777, nil)
	b.RegisterCommands()

	for _, c := range fake.Calls("setMyCommands") {
		if scope, _ := c["scope"].(map[string]any); scope["type"] == "all_group_chats" {
			t.Error("主 bot 不该注册群命令菜单")
		}
	}
	if fake.CountCalls("deleteMyCommands") == 0 {
		t.Error("主 bot 应清掉历史注册的群命令菜单")
	}

	// 对照组：工作 bot 仍注册群命令菜单。
	w, wfake, _ := testutil.NewTestBotDispatch(t, 777, 777, nil)
	w.RegisterCommands()
	found := false
	for _, c := range wfake.Calls("setMyCommands") {
		if scope, _ := c["scope"].(map[string]any); scope["type"] == "all_group_chats" {
			found = true
		}
	}
	if !found {
		t.Error("工作 bot 仍应注册群命令菜单")
	}
}

func hasTGUserCall(calls []map[string]any, uid int64) bool {
	for _, c := range calls {
		if scope, ok := c["scope"].(map[string]any); ok &&
			scope["type"] == "chat" && scope["chat_id"] == float64(uid) {
			return true
		}
		if c["chat_id"] == float64(uid) {
			return true
		}
	}
	return false
}

// TestEnsureAdminCommandsRetriesForSubAdmin：被指派为协作管理的次级管理员
// 启动时若尚未与 bot 建立私聊，setMyCommands / setChatMenuButton 都会失败；
// 首次交互时必须补注册两类入口，且成功之后不重复请求。
func TestEnsureAdminCommandsRetriesForSubAdmin(t *testing.T) {
	b, fake, sh := testutil.NewTestBotDispatch(t, 777, 777, nil)
	b.Cfg.PublicURL = "https://example.invalid"
	if err := sh.AddAdmin(888, "", 777); err != nil {
		t.Fatal(err)
	}
	if err := sh.SetBotAdmins(b.BotID(), []int64{888}); err != nil {
		t.Fatal(err)
	}

	fake.Err["setMyCommands"] = testutil.TGNotFound("setMyCommands", "chat not found")
	fake.Err["setChatMenuButton"] = testutil.TGNotFound("setChatMenuButton", "user not found")
	b.RegisterCommands()

	if !hasTGUserCall(fake.Calls("setMyCommands"), 888) ||
		!hasTGUserCall(fake.Calls("setChatMenuButton"), 888) {
		t.Fatal("启动时应为管理本 bot 的次级管理员尝试注册命令菜单与 Mini App 按钮")
	}

	// 模拟管理员首次私聊 bot：会话已存在，两类注册都应成功。
	delete(fake.Err, "setMyCommands")
	delete(fake.Err, "setChatMenuButton")
	fake.Reset()
	b.EnsureAdminCommands(888)

	if got := fake.CountCalls("setMyCommands"); got != 1 {
		t.Errorf("首次交互应补注册命令菜单一次，得到 %d 次", got)
	}
	menus := fake.Calls("setChatMenuButton")
	if len(menus) != 1 {
		t.Fatalf("首次交互应补注册 Mini App 按钮一次，得到 %d 次", len(menus))
	}
	btn, _ := menus[0]["menu_button"].(map[string]any)
	webApp, _ := btn["web_app"].(map[string]any)
	if menus[0]["chat_id"] != float64(888) || webApp["url"] != "https://example.invalid/miniapp?bot=42" {
		t.Errorf("Mini App 按钮参数不对：%+v", menus[0])
	}

	// 成功后不应每条消息都再请求一次。
	b.EnsureAdminCommands(888)
	if fake.CountCalls("setMyCommands") != 1 || fake.CountCalls("setChatMenuButton") != 1 {
		t.Error("已注册成功的菜单不应重复请求")
	}
}

// TestRegisterMenusOnlyForBotManagers：未管理某个 bot 的次级管理员，不应被
// 注册该 bot 的命令菜单或 Mini App 按钮，也不需要在那个 bot 私聊里启动会话。
func TestRegisterMenusOnlyForBotManagers(t *testing.T) {
	b, fake, sh := testutil.NewTestMainBotDispatch(t, 777, 777, nil)
	b.Cfg.PublicURL = "https://example.invalid"
	if err := sh.AddAdmin(888, "", 777); err != nil {
		t.Fatal(err)
	}

	b.RegisterCommands()
	if hasTGUserCall(fake.Calls("setMyCommands"), 888) ||
		hasTGUserCall(fake.Calls("setChatMenuButton"), 888) {
		t.Fatal("未管理主 bot 的次级管理员不应被注册命令菜单或 Mini App 按钮")
	}
	if !hasTGUserCall(fake.Calls("setMyCommands"), 777) ||
		!hasTGUserCall(fake.Calls("setChatMenuButton"), 777) {
		t.Fatal("主管理员仍应被注册命令菜单与 Mini App 按钮")
	}

	fake.Reset()
	b.EnsureAdminCommands(888)
	if fake.CountCalls("setMyCommands") != 0 || fake.CountCalls("setChatMenuButton") != 0 {
		t.Fatal("未管理主 bot 的次级管理员交互时也不应补注册菜单")
	}
}
