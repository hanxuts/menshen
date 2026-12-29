package antiad

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"menshen/internal/core"
	"menshen/internal/localvision"
	"menshen/internal/store"
)

func localVisionKey(group string, media visual) string {
	identity := media.uniqueID
	if identity == "" {
		identity = media.fileID
	}
	if identity == "" {
		return ""
	}
	return localvision.Revision() + ":" + group + "\x00" + identity
}

// inferLocalVisual 执行一次本地视觉推理。OCR 与 NSFW 共用同一份下载与
// 去重缓存；调用方决定是否记录失败日志（头像 OCR 失败用 Debug 即可，
// 消息识图仍按 Warning 记录）。
func inferLocalVisual(bot *core.Bot, snapshot *store.Snapshot, media visual,
	useOCR, useNSFW bool) (ocr, nsfw localvision.Result, ocrErr, nsfwErr error) {

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	slots := cachesOf(bot.Shared).localMedia
	admitted := false
	defer func() {
		if admitted {
			<-slots
		}
	}()
	var images [][]byte
	var partsErr error
	prepared := false
	load := func() ([][]byte, error) {
		if prepared {
			return images, partsErr
		}
		prepared = true
		if media.size > visionFileMax {
			partsErr = fmt.Errorf("文件超过 %d 字节", visionFileMax)
			return nil, partsErr
		}
		select {
		case <-ctx.Done():
			partsErr = ctx.Err()
			return nil, partsErr
		case slots <- struct{}{}:
			admitted = true
		}
		if partsErr = ctx.Err(); partsErr != nil {
			return nil, partsErr
		}
		file, err := fetchTGFile(bot, media.fileID)
		if err != nil {
			partsErr = err
			return nil, err
		}
		images, partsErr = visualImages(file, media)
		return images, partsErr
	}
	cache := &cachesOf(bot.Shared).localVision
	infer := func(group string) (localvision.Result, error) {
		key := localVisionKey(group, media)
		if key != "" {
			if cached, exists := cache.Get(key); exists {
				return cached, nil
			}
		}
		if bot.LocalModels == nil {
			return localvision.Result{}, errors.New("本地模型管理器未启用")
		}
		images, err := load()
		if err != nil {
			return localvision.Result{}, err
		}
		inferStart := time.Now()
		result, err := bot.LocalModels.Infer(ctx, localvision.Request{
			Images: images, OCR: group == "ocr", NSFW: group == "nsfw"})
		if bot.Metrics != nil {
			outcome := "ok"
			if err != nil {
				outcome = "error"
			}
			bot.Metrics.LocalVisionRequests.With(group, outcome).Inc()
			bot.Metrics.LocalVisionDuration.With(group).Observe(time.Since(inferStart).Seconds())
		}
		if err == nil && key != "" {
			cache.Set(key, result, visionTTL)
		}
		return result, err
	}
	if useNSFW {
		nsfw, nsfwErr = infer("nsfw")
	}
	if useOCR {
		ocr, ocrErr = infer("ocr")
	}
	return ocr, nsfw, ocrErr, nsfwErr
}

func describeVisual(bot *core.Bot, snapshot *store.Snapshot, media visual) (string, error) {
	useOCR := snapshot.SettingInt("antiad_local_ocr", 0) == 1
	useNSFW := snapshot.SettingInt("antiad_local_nsfw", 0) == 1
	if !useOCR && !useNSFW {
		return "", nil
	}
	ocrResult, nsfwResult, ocrErr, nsfwErr := inferLocalVisual(bot, snapshot, media, useOCR, useNSFW)
	for group, err := range map[string]error{"OCR": ocrErr, "NSFW": nsfwErr} {
		if err != nil {
			slog.Warn("反广告：本地视觉推理失败", "model", group, "err", err)
		}
	}
	var contents []string
	var ocrLines, nsfwLines, qrLines []string
	framePrefix := func(index int) string {
		if len(media.frames) == 0 {
			return ""
		}
		return fmt.Sprintf("Frame %d: ", index+1)
	}
	qrFrames := map[int]bool{}
	for index, frame := range ocrResult.Frames {
		if text := strings.TrimSpace(frame.Text); text != "" {
			ocrLines = append(ocrLines, framePrefix(index)+text)
		}
		qrFrames[index] = frame.QR
	}
	threshold := float64(snapshot.SettingInt("antiad_nsfw_threshold", 85)) / 100
	for index, frame := range nsfwResult.Frames {
		if frame.NSFW >= threshold {
			nsfwLines = append(nsfwLines, framePrefix(index)+fmt.Sprintf("疑似色情内容，本地分类分数 %.1f%%", frame.NSFW*100))
		}
		qrFrames[index] = qrFrames[index] || frame.QR
	}
	for index := range max(len(ocrResult.Frames), len(nsfwResult.Frames)) {
		if qrFrames[index] {
			qrLines = append(qrLines, framePrefix(index)+"[QR]")
		}
	}
	if len(ocrLines) > 0 {
		contents = append(contents, tag("ocr", core.TruncateRunes(oneLine(strings.Join(ocrLines, "\n")), visionDescMax)))
	}
	if len(nsfwLines) > 0 {
		contents = append(contents, tag("nsfw", strings.Join(nsfwLines, "；")))
	}
	if len(qrLines) > 0 {
		contents = append(contents, tag("qr", strings.Join(qrLines, "；")))
	}
	if len(contents) == 0 {
		return "", errors.Join(ocrErr, nsfwErr)
	}
	return media.render(strings.Join(contents, "\n")), nil
}
