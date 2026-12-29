package antiad

import (
	"log/slog"
	"strings"

	"menshen/internal/core"
	"menshen/internal/store"
	"menshen/internal/tg"
)

const (
	// avatarOCRMax 是头像 OCR 进入画像的最大字符数。头像通常字很少，
	// 留足空间但防止一张拼贴图把载荷撑大。
	avatarOCRMax = 200
	// pinnedSummaryMax 是频道置顶消息摘要的最大字符数。置顶消息可能是
	// 长公告或带按钮的推广帖，只取一份有界摘要作为资料证据。
	pinnedSummaryMax = 500
)

// avatarPhotoSource 选择 getChat 返回的头像文件：优先 640x640 的大图，
// 缺失时退回小图。头像 OCR 只需要能看清文字/二维码的尺寸。
func avatarPhotoSource(photo *tg.ChatPhoto) (fileID, uniqueID string) {
	if photo == nil {
		return "", ""
	}
	if photo.BigFileID != "" {
		return photo.BigFileID, photo.BigFileUniqueID
	}
	if photo.SmallFileID != "" {
		return photo.SmallFileID, photo.SmallFileUniqueID
	}
	return "", ""
}

// avatarOCR 对头像做本地 OCR + 二维码检测。未开启本地 OCR、头像没有文件
// 或推理失败时返回 nil：缺失只表示「没有可用证据」，不能当成可疑信号。
// 结果按 file_unique_id 进 localVision 缓存，同一个头像不会反复下载/推理。
func avatarOCR(b *core.Bot, snap *store.Snapshot, fileID, uniqueID string) *profileAvatar {
	if strings.TrimSpace(fileID) == "" || snap == nil ||
		snap.SettingInt("antiad_local_ocr", 0) != 1 {
		return nil
	}
	media := visual{fileID: fileID, uniqueID: uniqueID, tag: "avatar"}
	if b.LocalModels == nil {
		// 测试/未启用本地模型时仍允许命中已经缓存的结果，但没有缓存就
		// 不触发下载与失败日志。
		if _, ok := cachesOf(b.Shared).localVision.Get(localVisionKey("ocr", media)); !ok {
			return nil
		}
	}
	ocr, _, ocrErr, _ := inferLocalVisual(b, snap, media, true, false)
	if ocrErr != nil {
		slog.Debug("反广告：头像 OCR 失败", "err", ocrErr)
	}
	var texts []string
	qr := false
	for _, frame := range ocr.Frames {
		if text := strings.TrimSpace(frame.Text); text != "" {
			texts = append(texts, text)
		}
		qr = qr || frame.QR
	}
	text := core.TruncateRunes(oneLine(strings.Join(texts, " ")), avatarOCRMax)
	if text == "" && !qr {
		return nil
	}
	return &profileAvatar{OCR: text, QR: qr, uniqueID: uniqueID}
}

// attachLinkAvatar 给解析到的公开频道补头像 OCR；其他类型（用户、bot、群）
// 不做头像识别，避免把普通账号头像当广告证据。avatar 字段为空表示没有
// 图片、OCR 未开启或未识别出内容。
func attachLinkAvatar(b *core.Bot, snap *store.Snapshot, info *linkInfo) {
	if info == nil || info.Kind != "channel" || info.photoFileID == "" || info.Avatar != nil {
		return
	}
	info.Avatar = avatarOCR(b, snap, info.photoFileID, info.photoUniqueID)
}

// pinnedMessageSummary 提取频道置顶消息的文本、配文、按钮与链接摘要。
// 这里只渲染文本载荷，不下载置顶图片；头像识别走频道头像的 avatar 路径。
func pinnedMessageSummary(m *tg.Message) string {
	if m == nil {
		return ""
	}
	text := strings.TrimSpace(msgText(m))
	if text == "" {
		return ""
	}
	return core.TruncateRunes(oneLine(text), pinnedSummaryMax)
}
