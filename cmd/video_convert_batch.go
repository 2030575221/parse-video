package cmd

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/wujunwei928/parse-video/parser"
	"github.com/wujunwei928/parse-video/utils"
)

const (
	batchVideoConversionTimeout = 10 * time.Minute
	batchVideoConversionArchive = "parse-video-converted.zip"
)

type batchVideoConversionInput struct {
	shareText string
	ratio     string
}

type batchVideoConversionResult struct {
	path    string
	title   string
	ratio   string
	message string
}

func v1BatchVideoConvertHandler(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBatchFormBodyBytes)
	if err := c.Request.ParseForm(); err != nil {
		if sendBatchRequestTooLarge(c, err) {
			return
		}
		sendError(c, http.StatusBadRequest, ErrUnsupportedURL, "批量转换请求格式无效")
		return
	}

	shareTexts := c.Request.PostForm["share_text"]
	ratios := c.Request.PostForm["ratio"]
	if len(shareTexts) == 0 || len(shareTexts) != len(ratios) {
		sendError(c, http.StatusBadRequest, ErrMissingParameter, "请为每个视频提供分享链接和画幅比例")
		return
	}
	if message := validateBatchInputs(shareTexts); message != "" {
		sendError(c, http.StatusBadRequest, ErrUnsupportedURL, message)
		return
	}

	inputs := make([]batchVideoConversionInput, len(shareTexts))
	for index, shareText := range shareTexts {
		if _, supported := videoAspectRatios[ratios[index]]; !supported {
			sendError(c, http.StatusBadRequest, ErrUnsupportedURL, fmt.Sprintf("第 %d 项画幅比例无效", index+1))
			return
		}
		shareURL, err := utils.RegexpMatchUrlFromString(shareText)
		if err != nil || !parser.IsSupportedShareURL(shareURL) {
			sendError(c, http.StatusBadRequest, ErrUnsupportedURL, fmt.Sprintf("第 %d 项不是支持的视频分享链接", index+1))
			return
		}
		inputs[index] = batchVideoConversionInput{shareText: shareText, ratio: ratios[index]}
	}

	ffmpegPath, err := findFFmpegExecutable()
	if err != nil {
		sendError(c, http.StatusServiceUnavailable, ErrConversionUnavailable, "服务器尚未安装 FFmpeg，暂时无法转换视频")
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), batchVideoConversionTimeout)
	defer cancel()
	results := convertBatchVideos(ctx, inputs, ffmpegPath)
	defer func() {
		for _, result := range results {
			if result.path != "" {
				_ = os.Remove(result.path)
			}
		}
	}()

	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": batchVideoConversionArchive}))
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Status(http.StatusOK)

	archive := zip.NewWriter(c.Writer)
	manifest := make([]string, 0, len(results)+1)
	manifest = append(manifest, "视频批量转换结果")
	usedNames := make(map[string]int, len(results))
	for index, result := range results {
		if result.message != "" || result.path == "" {
			message := result.message
			if message == "" {
				message = "视频转换未完成"
			}
			manifest = append(manifest, fmt.Sprintf("第 %d 项（%s）：失败（%s）", index+1, result.ratio, message))
			continue
		}

		filename := sanitizeFilename(result.title) + "_" + strings.ReplaceAll(result.ratio, ":", "-") + ".mp4"
		filename = nextBatchFilename(filename, usedNames)
		file, err := os.Open(result.path)
		if err != nil {
			manifest = append(manifest, fmt.Sprintf("第 %d 项（%s）：读取转换文件失败", index+1, result.ratio))
			continue
		}
		entry, err := archive.CreateHeader(&zip.FileHeader{Name: filename, Method: zip.Store, Modified: time.Now()})
		if err == nil {
			_, err = io.Copy(entry, file)
		}
		_ = file.Close()
		if err != nil {
			_ = archive.Close()
			c.Abort()
			return
		}
		manifest = append(manifest, fmt.Sprintf("第 %d 项（%s）：已保存为 %s", index+1, result.ratio, filename))
	}

	manifestWriter, err := archive.Create("README.txt")
	if err == nil {
		_, err = io.WriteString(manifestWriter, strings.Join(manifest, "\n")+"\n")
	}
	if err != nil {
		_ = archive.Close()
		c.Abort()
		return
	}
	if err := archive.Close(); err != nil {
		c.Abort()
	}
}

func convertBatchVideos(ctx context.Context, inputs []batchVideoConversionInput, ffmpegPath string) []batchVideoConversionResult {
	results := make([]batchVideoConversionResult, len(inputs))
	jobs := make(chan int, len(inputs))
	for index := range inputs {
		jobs <- index
	}
	close(jobs)

	workerCount := min(cap(videoConversionSlots), len(inputs))
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for index := range jobs {
				select {
				case videoConversionSlots <- struct{}{}:
					path, title, failure := convertVideoCopy(ctx, inputs[index].shareText, inputs[index].ratio, ffmpegPath)
					<-videoConversionSlots
					results[index] = batchVideoConversionResult{path: path, title: title, ratio: inputs[index].ratio}
					if failure != nil {
						results[index].message = failure.message
					}
				case <-ctx.Done():
					results[index] = batchVideoConversionResult{ratio: inputs[index].ratio, message: batchVideoConversionContextError(ctx)}
				}
			}
		}()
	}
	workers.Wait()
	return results
}

func batchVideoConversionContextError(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "批量转换超时，请减少视频数量后重试"
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return "转换已取消"
	}
	return "视频转换失败"
}
