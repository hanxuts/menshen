package panel

import (
	"encoding/json"
	"net/http"
	"testing"

	"menshen/internal/testutil"
)

// TestMiniLogDetailReportsActualMuteDuration：Mini App 与桌面端共用 log/logs
// 接口，必须带回实际禁言时长和按它渲染的 action_label，页面才能与 bot 消息
// 保持一致。
func TestMiniLogDetailReportsActualMuteDuration(t *testing.T) {
	env := newMiniEnv(t)
	init := env.adminInit()
	insert := func(text string, muteMinutes int64) int64 {
		res, err := env.sh.Store.Write.Exec(`INSERT INTO antiad_log
			(bot_id,chat_id,user_id,message_id,text,verdict,confidence,decider,
			 ad_kind,action,mute_minutes,reason,created_at)
			VALUES (?,?,?,?,?,'ad',0.9,'llm','scam','deleted_muted',?,'判定',?)`,
			testutil.TestBotID, -100, 555, 1, text, muteMinutes, env.now)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	shortID := insert("限时广告", 5)
	permID := insert("永久广告", 0)

	cases := []struct {
		id      int64
		minutes float64
		label   string
	}{
		{shortID, 5, "删除消息 + 禁言 5 分钟"},
		{permID, 0, "删除消息 + 永久禁言"},
	}
	for _, c := range cases {
		w := miniDo(t, env.h, testutil.TestToken, init, testutil.TestBotID, "log",
			map[string]any{"id": c.id})
		if w.Code != http.StatusOK {
			t.Fatalf("log 详情应 200，得到 %d：%s", w.Code, w.Body.String())
		}
		var out struct {
			MuteMinutes float64 `json:"mute_minutes"`
			ActionLabel string  `json:"action_label"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.MuteMinutes != c.minutes || out.ActionLabel != c.label {
			t.Errorf("记录 #%d：mute_minutes=%v action_label=%q，期望 %v / %q",
				c.id, out.MuteMinutes, out.ActionLabel, c.minutes, c.label)
		}
	}

	w := miniDo(t, env.h, testutil.TestToken, init, testutil.TestBotID, "logs",
		map[string]any{"verdict": "deleted"})
	if w.Code != http.StatusOK {
		t.Fatalf("logs 应 200，得到 %d：%s", w.Code, w.Body.String())
	}
	var list struct {
		Logs []struct {
			ID          int64   `json:"id"`
			MuteMinutes float64 `json:"mute_minutes"`
			ActionLabel string  `json:"action_label"`
		} `json:"logs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	for _, row := range list.Logs {
		seen[row.ID] = true
		if row.ID == shortID && (row.MuteMinutes != 5 || row.ActionLabel != "删除消息 + 禁言 5 分钟") {
			t.Errorf("列表里的限时记录不对：%+v", row)
		}
		if row.ID == permID && (row.MuteMinutes != 0 || row.ActionLabel != "删除消息 + 永久禁言") {
			t.Errorf("列表里的永久记录不对：%+v", row)
		}
	}
	if !seen[shortID] || !seen[permID] {
		t.Errorf("列表应包含两条记录，得到 %v", seen)
	}
}
