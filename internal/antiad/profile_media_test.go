package antiad

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"menshen/internal/localvision"
	"menshen/internal/testutil"
	"menshen/internal/tg"
)

func profileChatFixture() (userJSON, channelJSON string) {
	userJSON = `{"ok":true,"result":{"id":7001,"type":"private","first_name":"Alice",` +
		`"username":"alice","bio":"个人频道见主页","personal_chat":{"id":-100123,"type":"channel",` +
		`"title":"Alice 频道","username":"AliceCh"},"photo":{"small_file_id":"u-small",` +
		`"small_file_unique_id":"u-small-u","big_file_id":"u-big","big_file_unique_id":"u-big-u"}}}`
	channelJSON = `{"ok":true,"result":{"id":-100123,"type":"channel","title":"Alice 频道",` +
		`"username":"AliceCh","description":"频道简介 日入5000","photo":{"small_file_id":"c-small",` +
		`"small_file_unique_id":"c-small-u","big_file_id":"c-big","big_file_unique_id":"c-big-u"},` +
		`"pinned_message":{"message_id":9,"date":1,"chat":{"id":-100123,"type":"channel"},` +
		`"text":"置顶 加微信 abc","reply_markup":{"inline_keyboard":[[{"text":"领取福利",` +
		`"url":"https://t.me/example"}]]}}}}`
	return
}

// TestEnrichSenderPersonalChannelAvatarAndPinned：原生 personal_chat 即使没有
// 写进 bio，也要补出频道名称/简介/置顶/头像；用户头像 OCR 也进入画像，
// 且第二次判定走缓存不重复请求 TG。
func TestEnrichSenderPersonalChannelAvatarAndPinned(t *testing.T) {
	b, fake := testutil.NewTestBot(t, 1)
	if err := b.PutSetting("antiad_local_ocr", "1"); err != nil {
		t.Fatal(err)
	}
	userJSON, channelJSON := profileChatFixture()
	fake.RespFunc = func(method string, payload map[string]any) (string, bool) {
		if method != "getChat" {
			return "", false
		}
		switch fmt.Sprint(payload["chat_id"]) {
		case "7001":
			return userJSON, true
		case "@AliceCh":
			return channelJSON, true
		}
		return `{"ok":false,"description":"chat not found"}`, true
	}
	cacheLocalResult(b, visual{fileID: "u-big", uniqueID: "u-big-u", tag: "avatar"},
		"ocr", localvision.FrameResult{Text: "头像 日入5000", QR: true})
	cacheLocalResult(b, visual{fileID: "c-big", uniqueID: "c-big-u", tag: "avatar"},
		"ocr", localvision.FrameResult{Text: "频道头像 加V"})

	p := senderProfile{UserID: 7001}
	enrichSender(b, &p)
	if p.Bio != "个人频道见主页" {
		t.Errorf("bio = %q", p.Bio)
	}
	if p.Avatar == nil || p.Avatar.OCR != "头像 日入5000" || !p.Avatar.QR ||
		p.Avatar.uniqueID != "u-big-u" {
		t.Errorf("用户头像 OCR = %+v", p.Avatar)
	}
	pc := p.PersonalChannel
	if pc == nil {
		t.Fatal("未解析 personal_chat")
	}
	if pc.Handle != "AliceCh" || pc.Title != "Alice 频道" ||
		pc.About != "频道简介 日入5000" ||
		!strings.Contains(pc.Pinned, "置顶 加微信 abc") ||
		!strings.Contains(pc.Pinned, "领取福利") {
		t.Errorf("personal_channel = %+v", pc)
	}
	if pc.Avatar == nil || pc.Avatar.OCR != "频道头像 加V" {
		t.Errorf("频道头像 OCR = %+v", pc.Avatar)
	}
	if fake.CountCalls("getChat") != 2 {
		t.Errorf("getChat 应只查用户和公开频道各一次，实际 %d 次", fake.CountCalls("getChat"))
	}
	if fake.CountCalls("getFile") != 0 {
		t.Errorf("OCR 已缓存时不应下载头像，实际 getFile %d 次", fake.CountCalls("getFile"))
	}

	p2 := senderProfile{UserID: 7001}
	enrichSender(b, &p2)
	if fake.CountCalls("getChat") != 2 {
		t.Errorf("二次画像应命中缓存，getChat 实际 %d 次", fake.CountCalls("getChat"))
	}
	if p2.PersonalChannel == nil || p2.Avatar == nil {
		t.Fatalf("缓存后画像不完整: %+v", p2)
	}
}

// TestResolveProfileLinksChannelMedia：简介里的公开频道链接除了原有标题/
// 简介，也要带上置顶消息与频道头像 OCR。
func TestResolveProfileLinksChannelMedia(t *testing.T) {
	b, fake := testutil.NewTestBot(t, 1)
	if err := b.PutSetting("antiad_local_ocr", "1"); err != nil {
		t.Fatal(err)
	}
	_, channelJSON := profileChatFixture()
	fake.RespFunc = func(method string, payload map[string]any) (string, bool) {
		if method != "getChat" {
			return "", false
		}
		switch fmt.Sprint(payload["chat_id"]) {
		case "7002":
			return `{"ok":true,"result":{"id":7002,"type":"private","first_name":"Bob",` +
				`"bio":"频道 @BioCh"}}`, true
		case "@BioCh":
			return strings.ReplaceAll(channelJSON, `"username":"AliceCh"`, `"username":"BioCh"`), true
		}
		return `{"ok":false,"description":"chat not found"}`, true
	}
	cacheLocalResult(b, visual{fileID: "c-big", uniqueID: "c-big-u", tag: "avatar"},
		"ocr", localvision.FrameResult{Text: "频道头像 加V"})

	p := senderProfile{UserID: 7002}
	enrichSender(b, &p)
	if len(p.BioLinks) != 1 {
		t.Fatalf("bio_links = %+v", p.BioLinks)
	}
	got := p.BioLinks[0]
	if got.Kind != "channel" || got.Handle != "BioCh" || got.Title != "Alice 频道" ||
		got.About != "频道简介 日入5000" ||
		!strings.Contains(got.Pinned, "置顶 加微信 abc") ||
		got.Avatar == nil || got.Avatar.OCR != "频道头像 加V" {
		t.Errorf("bio link 频道 = %+v", got)
	}
}

// TestAvatarFallbackFromProfilePhotos：getChat 没返回 photo 时，头像 OCR
// 兜底用 getUserProfilePhotos；查到后写缓存，不重复请求。
func TestAvatarFallbackFromProfilePhotos(t *testing.T) {
	b, fake := testutil.NewTestBot(t, 1)
	if err := b.PutSetting("antiad_local_ocr", "1"); err != nil {
		t.Fatal(err)
	}
	fake.RespFunc = func(method string, payload map[string]any) (string, bool) {
		switch method {
		case "getChat":
			return `{"ok":true,"result":{"id":7003,"type":"private","first_name":"Carol"}}`, true
		case "getUserProfilePhotos":
			return `{"ok":true,"result":{"total_count":1,"photos":[[{"file_id":"fallback-a",` +
				`"file_unique_id":"fallback-u","width":640,"height":640}]]}}`, true
		}
		return "", false
	}
	cacheLocalResult(b, visual{fileID: "fallback-a", uniqueID: "fallback-u", tag: "avatar"},
		"ocr", localvision.FrameResult{Text: "头像联系方式"})

	p := senderProfile{UserID: 7003}
	enrichSender(b, &p)
	if p.Avatar == nil || p.Avatar.OCR != "头像联系方式" || p.Avatar.uniqueID != "fallback-u" {
		t.Fatalf("兜底头像 OCR = %+v", p.Avatar)
	}
	if fake.CountCalls("getUserProfilePhotos") != 1 {
		t.Errorf("应查询一次头像列表，实际 %d", fake.CountCalls("getUserProfilePhotos"))
	}
	p2 := senderProfile{UserID: 7003}
	enrichSender(b, &p2)
	if fake.CountCalls("getUserProfilePhotos") != 1 {
		t.Errorf("二次画像应复用头像缓存，实际 %d", fake.CountCalls("getUserProfilePhotos"))
	}
}

// TestAvatarOCRDisabledSkipsProfilePhotos：没开本地 OCR 时不查头像、不下载，
// 避免无谓的 TG 往返与本地推理。
func TestAvatarOCRDisabledSkipsProfilePhotos(t *testing.T) {
	b, fake := testutil.NewTestBot(t, 1)
	fake.RespFunc = func(method string, payload map[string]any) (string, bool) {
		if method == "getChat" {
			return `{"ok":true,"result":{"id":7004,"type":"private","first_name":"D",` +
				`"photo":{"big_file_id":"u-big","big_file_unique_id":"u-big-u"}}}`, true
		}
		return "", false
	}
	p := senderProfile{UserID: 7004}
	enrichSender(b, &p)
	if p.Avatar != nil {
		t.Fatalf("本地 OCR 关闭时不应有头像 OCR 结果: %+v", p.Avatar)
	}
	if fake.CountCalls("getUserProfilePhotos") != 0 || fake.CountCalls("getFile") != 0 {
		t.Errorf("关闭 OCR 仍有头像请求: photos=%d getFile=%d",
			fake.CountCalls("getUserProfilePhotos"), fake.CountCalls("getFile"))
	}
}

// TestProfileMediaEvidenceAndFingerprint：个人频道/头像证据要进入一致性门
// 语料；资料指纹必须随频道、置顶、头像变化而失效。
func TestProfileMediaEvidenceAndFingerprint(t *testing.T) {
	base := senderProfile{
		Username: "u", FirstName: "N", Bio: "bio",
	}
	media := base
	media.Avatar = &profileAvatar{OCR: "头像加微信", QR: true, uniqueID: "a1"}
	media.PersonalChannel = &profileChannel{
		Handle: "ch", Title: "频道名", About: "频道简介 日入5000", Pinned: "置顶 私聊领福利",
		Avatar: &profileAvatar{OCR: "频道头像加V", uniqueID: "c1"},
	}
	media.BioLinks = []linkInfo{{
		Handle: "link", Kind: "channel", Title: "链接频道", About: "链接简介",
		Pinned: "链接置顶 联系 @kf", Avatar: &profileAvatar{OCR: "链接头像", uniqueID: "l1"},
	}}

	corpus := evidenceCorpus(adState{Sender: media})
	for _, want := range []string{"头像加微信", "[QR]", "频道名", "频道简介 日入5000",
		"置顶 私聊领福利", "频道头像加V", "链接置顶 联系 @kf", "链接头像"} {
		if !strings.Contains(corpus, want) {
			t.Errorf("evidenceCorpus 缺 %q:\n%s", want, corpus)
		}
	}
	v := adVerdict{IsAd: true, Kind: "promo", Evidence: []string{
		"头像加微信", "频道名", "置顶 私聊领福利", "链接置顶 联系 @kf",
	}}
	if misses := evidenceMisses(adState{Sender: media}, v); len(misses) != 0 {
		t.Fatalf("频道/头像证据未通过一致性门: %v", misses)
	}

	h0 := profileHash(base)
	changedAvatar := media
	changedAvatar.Avatar = &profileAvatar{OCR: "头像加微信", QR: true, uniqueID: "a2"}
	if profileHash(changedAvatar) == profileHash(media) {
		t.Error("头像文件变化后资料指纹应失效")
	}
	changedPinned := media
	pc := *media.PersonalChannel
	pc.Pinned = "置顶改了"
	changedPinned.PersonalChannel = &pc
	if profileHash(changedPinned) == profileHash(media) {
		t.Error("频道置顶变化后资料指纹应失效")
	}
	changedAbout := media
	pc2 := *media.PersonalChannel
	pc2.About = "频道简介改了"
	changedAbout.PersonalChannel = &pc2
	if profileHash(changedAbout) == profileHash(media) {
		t.Error("频道简介变化后资料指纹应失效")
	}
	withLink := base
	withLink.BioLinks = []linkInfo{{Handle: "link", Kind: "channel", Title: "T"}}
	if profileHash(withLink) == h0 {
		t.Error("简介挂链变化后资料指纹应失效")
	}
}

func TestProfileLogTextIncludesChannelAndAvatar(t *testing.T) {
	p := senderProfile{
		UserID: 1, Bio: "自我介绍",
		Avatar: &profileAvatar{OCR: "头像加威", QR: true},
		PersonalChannel: &profileChannel{
			Handle: "ch", Title: "频道名", About: "频道简介", Pinned: "置顶内容",
			Avatar: &profileAvatar{OCR: "频道头像"},
		},
	}
	got := profileLogText(&tg.TGUser{ID: 1, FirstName: "Alice"}, p, adVerdict{Kind: "promo"})
	for _, want := range []string{"［入群资料检查］", "简介: 自我介绍", "个人频道: @ch 频道名",
		"频道简介: 频道简介", "频道置顶: 置顶内容", "头像: 头像加威；二维码",
		"频道头像: 频道头像", "类型: promo"} {
		if !strings.Contains(got, want) {
			t.Errorf("profileLogText 缺 %q:\n%s", want, got)
		}
	}
}

// TestColdJudgeSendsProfileMediaToAI：冷判定确实把原生个人频道与头像 OCR
// 放进送检载荷，而不只是保存在画像结构里。
func TestColdJudgeSendsProfileMediaToAI(t *testing.T) {
	b, fake := testutil.NewTestBot(t, 1)
	testutil.EnableAntiad(t, b, -100)
	if err := b.PutSetting("antiad_local_ocr", "1"); err != nil {
		t.Fatal(err)
	}
	userJSON, channelJSON := profileChatFixture()
	fake.RespFunc = func(method string, payload map[string]any) (string, bool) {
		if method != "getChat" {
			return "", false
		}
		switch fmt.Sprint(payload["chat_id"]) {
		case "7001":
			return userJSON, true
		case "@AliceCh":
			return channelJSON, true
		}
		return `{"ok":false,"description":"chat not found"}`, true
	}
	cacheLocalResult(b, visual{fileID: "u-big", uniqueID: "u-big-u", tag: "avatar"},
		"ocr", localvision.FrameResult{Text: "头像 日入5000", QR: true})
	cacheLocalResult(b, visual{fileID: "c-big", uniqueID: "c-big-u", tag: "avatar"},
		"ocr", localvision.FrameResult{Text: "频道头像 加V"})

	var seen atomic.Value
	seen.Store("")
	fakeAI(t, b, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/systemone") {
			data, _ := io.ReadAll(r.Body)
			seen.Store(string(data))
			w.Write([]byte(soReply("clean", 0.95, "none", "message")))
			return
		}
		w.Write([]byte(llmReply(false, 0.95, "none", "message")))
	})
	conf := testutil.ChatConfOf(t, b, -100)
	coldJudge(b, conf, &tg.TGUser{ID: 7001, FirstName: "Alice", Username: "alice"})
	body := viewBody(seen.Load().(string))
	for _, want := range []string{"personal_channel", "AliceCh", "频道简介 日入5000",
		"置顶 加微信 abc", "avatar", "头像 日入5000", "频道头像 加V"} {
		if !strings.Contains(body, want) {
			t.Errorf("冷判定送检载荷缺 %q:\n%s", want, body)
		}
	}
}

func TestSenderProfileSanitizesProfileMedia(t *testing.T) {
	p := senderProfile{
		Avatar: &profileAvatar{OCR: tryWrapObf("头像加微信")},
		PersonalChannel: &profileChannel{
			Title: tryWrapObf("频道名"), About: tryWrapObf("频道简介"),
			Pinned: tryWrapObf("频道置顶"),
			Avatar: &profileAvatar{OCR: tryWrapObf("频道头像")},
		},
		BioLinks: []linkInfo{{
			Pinned: tryWrapObf("链接置顶"),
			Avatar: &profileAvatar{OCR: tryWrapObf("链接头像")},
		}},
	}
	got := (adState{Sender: p}).sanitized().Sender
	if got.Avatar.OCR != "头像加微信" || got.PersonalChannel.Title != "频道名" ||
		got.PersonalChannel.About != "频道简介" || got.PersonalChannel.Pinned != "频道置顶" ||
		got.PersonalChannel.Avatar.OCR != "频道头像" ||
		got.BioLinks[0].Pinned != "链接置顶" || got.BioLinks[0].Avatar.OCR != "链接头像" {
		t.Fatalf("新资料字段未净化: %+v", got)
	}
}

// TestEnrichSenderPrivatePersonalChannel：没有公开用户名的个人频道只保留
// getChat 给到的标题，不再猜测查询；缺失详情不能影响判定。
func TestEnrichSenderPrivatePersonalChannel(t *testing.T) {
	b, fake := testutil.NewTestBot(t, 1)
	fake.RespFunc = func(method string, payload map[string]any) (string, bool) {
		if method == "getChat" {
			return `{"ok":true,"result":{"id":7005,"type":"private","first_name":"E",` +
				`"personal_chat":{"id":-100555,"type":"channel","title":"私密频道"}}}`, true
		}
		return "", false
	}
	p := senderProfile{UserID: 7005}
	enrichSender(b, &p)
	if p.PersonalChannel == nil || p.PersonalChannel.Title != "私密频道" ||
		p.PersonalChannel.Handle != "" || p.PersonalChannel.About != "" ||
		p.PersonalChannel.Pinned != "" || p.PersonalChannel.Avatar != nil {
		t.Fatalf("私密个人频道画像 = %+v", p.PersonalChannel)
	}
	if fake.CountCalls("getChat") != 1 {
		t.Errorf("无用户名时只应查用户 getChat 一次，实际 %d 次", fake.CountCalls("getChat"))
	}
}
