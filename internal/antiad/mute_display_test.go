package antiad

import (
	"strings"
	"testing"
	"time"

	"menshen/internal/testutil"
)

// TestMuteDurationRecordedAndRendered：复判给的限时禁言必须原样落库，页面
// 与群内提示都显示实际时长，不能按当前 bot 设置渲染成永久或别的时长。
func TestMuteDurationRecordedAndRendered(t *testing.T) {
	b, fake := testutil.NewTestBot(t, 1)
	testutil.EnableAntiad(t, b, -100)
	if err := b.PutBotSetting(b.BotID(), "antiad_mute_minutes", "0"); err != nil {
		t.Fatal(err)
	}
	fakeAIWith(t, b, soReply("ad", 0.88, "scam", "message"),
		llmReplyDec(true, "scam", "message", true, muteShort))

	msg := testutil.GroupMsg(-100, 42, 7, "日入过万 私聊")
	HandleGroupMessage(b, msg)
	waitIdle(t, b)

	var id, muteMinutes int64
	var action string
	if err := b.Store.Read.QueryRow(`SELECT id,action,mute_minutes FROM antiad_log
		ORDER BY id DESC LIMIT 1`).Scan(&id, &action, &muteMinutes); err != nil {
		t.Fatal(err)
	}
	if action != "deleted_muted" || muteMinutes != 5 {
		t.Fatalf("应记录实际禁言 5 分钟，得到 action=%q mute_minutes=%d", action, muteMinutes)
	}
	row, ok := LoadAdLog(b.Store, id)
	if !ok {
		t.Fatal("LoadAdLog 失败")
	}
	text, _ := RenderAdRecord(b, row)
	if !strings.Contains(text, "删除消息 + 禁言 5 分钟") {
		t.Errorf("记录卡片应显示实际禁言时长:\n%s", text)
	}
	if strings.Contains(text, "永久禁言") {
		t.Errorf("记录卡片不应出现永久禁言:\n%s", text)
	}

	// 复判意见是永久禁言，但最终动作受老成员豁免变成只删：群内提示必须
	// 写实际执行的「删除消息」，不能照抄模型意见。
	v := adVerdict{IsAd: true, Planned: true, Delete: true, Mute: muteForever,
		Kind: "scam", Decider: "llm"}
	act := adAction{Delete: true, Alert: true, Name: "deleted"}
	brief, _ := renderAdAlertBrief(b, msg, v, act, "", id, false)
	if !strings.Contains(brief, "已删除") || strings.Contains(brief, "永久禁言") {
		t.Errorf("群内提示应按实际动作渲染:\n%s", brief)
	}

	// 复判给的 5 分钟在群内提示中也必须是 5 分钟。
	act2 := adAction{Delete: true, Mute: true, MuteFor: tempMute, Alert: true,
		Name: "deleted_muted"}
	brief2, _ := renderAdAlertBrief(b, msg, adVerdict{IsAd: true, Planned: true,
		Delete: true, Mute: muteShort, Kind: "scam", Decider: "llm"},
		act2, "", id, false)
	if !strings.Contains(brief2, "删除消息 + 禁言 5 分钟") {
		t.Errorf("群内提示应显示实际 5 分钟:\n%s", brief2)
	}

	// 实际请求也应是限时 5 分钟（带 until_date），而不是按 bot 设置永久。
	mutes := fake.Calls("restrictChatMember")
	if len(mutes) == 0 {
		t.Fatal("应当禁言")
	}
	until, _ := mutes[len(mutes)-1]["until_date"].(float64)
	if until <= float64(time.Now().Unix()) {
		t.Errorf("限时禁言应带未来 until_date，得到 %v", mutes[len(mutes)-1])
	}
}

// TestPermanentPlannedMuteHonorsVerdict：复判明确给永久禁言时，即使群设置
// 是 5 分钟，实际禁言与页面文案都应是永久；记录里必须留下 mute_minutes=0。
func TestPermanentPlannedMuteHonorsVerdict(t *testing.T) {
	b, fake := testutil.NewTestBot(t, 1)
	testutil.EnableAntiad(t, b, -100)
	if err := b.PutBotSetting(b.BotID(), "antiad_mute_minutes", "5"); err != nil {
		t.Fatal(err)
	}
	fakeAIWith(t, b, soReply("ad", 0.88, "scam", "message"),
		llmReplyDec(true, "scam", "message", true, muteForever))

	HandleGroupMessage(b, testutil.GroupMsg(-100, 43, 8, "永久禁言广告"))
	waitIdle(t, b)

	var action string
	var muteMinutes int64
	if err := b.Store.Read.QueryRow(`SELECT action,mute_minutes FROM antiad_log
		ORDER BY id DESC LIMIT 1`).Scan(&action, &muteMinutes); err != nil {
		t.Fatal(err)
	}
	if action != "deleted_muted" || muteMinutes != 0 {
		t.Fatalf("应记录永久禁言 mute_minutes=0，得到 action=%q mute=%d", action, muteMinutes)
	}
	mutes := fake.Calls("restrictChatMember")
	if len(mutes) == 0 {
		t.Fatal("应当禁言")
	}
	if _, has := mutes[len(mutes)-1]["until_date"]; has {
		t.Errorf("永久禁言不应带 until_date: %v", mutes[len(mutes)-1])
	}
}

// TestGbanDoesNotShortenPermanentMute：联封是判定之后异步扇出的。它原本会
// 按群设置 5 分钟重发 restrictChatMember，把刚落的永久禁言覆盖成 5 分钟。
// 现在必须保留更重的永久禁言，并把实际时长写进 gban_muted 流水。
func TestGbanDoesNotShortenPermanentMute(t *testing.T) {
	b, fake := testutil.NewTestBot(t, 1)
	testutil.EnableAntiad(t, b, -100)
	if err := b.PutBotSetting(b.BotID(), "antiad_mute_minutes", "5"); err != nil {
		t.Fatal(err)
	}
	// 刚落下一条永久禁言。
	logAd(b, testutil.GroupMsg(-100, 555, 1, "广告"), adVerdict{IsAd: true,
		Kind: "scam", Decider: "llm"}, "deleted_muted", "", 0)

	conf := testutil.ChatConfOf(t, b, -100)
	fake.Reset()
	act, minutes, ok, desc := gbanApply(b, conf, 555)
	if !ok || act != "mute" || minutes != 0 {
		t.Fatalf("联封应沿用永久禁言，得到 act=%q minutes=%d ok=%v desc=%q",
			act, minutes, ok, desc)
	}
	mutes := fake.Calls("restrictChatMember")
	if len(mutes) == 0 {
		t.Fatal("联封应执行禁言")
	}
	if _, has := mutes[len(mutes)-1]["until_date"]; has {
		t.Errorf("现有永久禁言不能被联封降级成限时: %v", mutes[len(mutes)-1])
	}

	gbanLogAction(b, -100, 555, act, minutes)
	var loggedAction string
	var loggedMinutes int64
	if err := b.Store.Read.QueryRow(`SELECT action,mute_minutes FROM antiad_log
		WHERE action='gban_muted' ORDER BY id DESC LIMIT 1`).Scan(&loggedAction, &loggedMinutes); err != nil {
		t.Fatal(err)
	}
	if loggedAction != "gban_muted" || loggedMinutes != 0 {
		t.Errorf("gban_muted 应记录实际永久禁言，得到 %q %d", loggedAction, loggedMinutes)
	}
}

// TestGbanKeepsLongerRemainingMute：现有更长的限时禁言也不能被较短的群
// 设置缩短。
func TestGbanKeepsLongerRemainingMute(t *testing.T) {
	b, fake := testutil.NewTestBot(t, 1)
	testutil.EnableAntiad(t, b, -100)
	if err := b.PutBotSetting(b.BotID(), "antiad_mute_minutes", "5"); err != nil {
		t.Fatal(err)
	}
	logAd(b, testutil.GroupMsg(-100, 556, 1, "广告"), adVerdict{IsAd: true,
		Kind: "scam", Decider: "llm"}, "deleted_muted", "", 60)

	conf := testutil.ChatConfOf(t, b, -100)
	fake.Reset()
	act, minutes, ok, _ := gbanApply(b, conf, 556)
	if !ok || act != "mute" || minutes < 55 {
		t.Fatalf("联封不应缩短现有 60 分钟禁言，得到 %d 分钟", minutes)
	}
	mutes := fake.Calls("restrictChatMember")
	if len(mutes) == 0 {
		t.Fatal("联封应执行禁言")
	}
	if _, has := mutes[len(mutes)-1]["until_date"]; !has {
		t.Errorf("限时禁言应带 until_date: %v", mutes[len(mutes)-1])
	}
}
