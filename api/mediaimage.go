package api

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MediaImage 是素材管理图库中的图片，其 URL 以 qqbot-media:// 开头，可用于 Markdown 消息。
// 官方文档说图片最后一次被引用后 90 天过期且单机器人上限 100 张，这两点没有实测过。
type MediaImage struct {
	ID         string
	URL        string
	FileName   string
	PreviewURL string
	TTL        time.Duration // 仅上传返回有值
	CreatedAt  Time          // 仅列表返回有值
	ExpireAt   Time          // 仅列表返回有值
}

// MediaImagePage 是素材管理图片列表的一页。
type MediaImagePage struct {
	Page[MediaImage]
	Total int
}

type wireMediaImage struct {
	ImageID    string       `json:"image_id"`
	URL        string       `json:"url"`
	FileName   string       `json:"file_name"`
	PreviewURL string       `json:"preview_url"`
	TTL        uintOrString `json:"ttl"`
	CreatedAt  uintOrString `json:"created_at"`
	ExpiresAt  uintOrString `json:"expires_at"`
}

func (w *wireMediaImage) mediaImage() MediaImage {
	return MediaImage{
		ID:         w.ImageID,
		URL:        w.URL,
		FileName:   w.FileName,
		PreviewURL: w.PreviewURL,
		TTL:        durationOf(int64(w.TTL), time.Second),
		CreatedAt:  unixTime(int64(w.CreatedAt)),
		ExpireAt:   unixTime(int64(w.ExpiresAt)),
	}
}

func unixTime(sec int64) Time {
	if sec == 0 {
		return Time{}
	}
	return Time{time.Unix(sec, 0).UTC()}
}

// MediaImageUpload 是上传到素材管理的图片参数，三个字段均必填。
type MediaImageUpload struct {
	FileName    string // 例如 cat.png
	ContentType string // MIME 类型，须与 FileName 扩展名一致
	Data        []byte
}

// UploadMediaImage 上传图片到素材管理，对应 POST /v2/media-images/prepare 与 POST /v2/media-images/complete。
// 存储服务器拒绝 PUT 时可用 errors.As 取出 [*StorageError]。
func (c *Client) UploadMediaImage(ctx context.Context, img MediaImageUpload) (MediaImage, error) {
	const (
		prepareRoute  = "POST /v2/media-images/prepare"
		completeRoute = "POST /v2/media-images/complete"
	)
	fileName, contentType, data := img.FileName, img.ContentType, img.Data
	switch {
	case fileName == "":
		return MediaImage{}, invalid(prepareRoute, "file_name is empty")
	case contentType == "":
		return MediaImage{}, invalid(prepareRoute, "content_type is empty")
	case len(data) == 0:
		return MediaImage{}, invalid(prepareRoute, "data is empty")
	}
	sum5, sum1 := md5.Sum(data), sha1.Sum(data)
	prepare := struct {
		FileName    string `json:"file_name"`
		FileSize    int    `json:"file_size"`
		ContentType string `json:"content_type"`
		MD5         string `json:"md5"`
		SHA1        string `json:"sha1"`
	}{fileName, len(data), contentType, hex.EncodeToString(sum5[:]), hex.EncodeToString(sum1[:])}
	prepared, err := callJSON[struct {
		UploadID     string `json:"upload_id"`
		PresignedURL string `json:"presigned_url"`
	}](ctx, c, prepare, prepareRoute)
	if err != nil {
		return MediaImage{}, err
	}
	if prepared.UploadID == "" {
		return MediaImage{}, fmt.Errorf("api: %s: response has no upload_id", prepareRoute)
	}
	if !validPresignedURL(prepared.PresignedURL) {
		return MediaImage{}, fmt.Errorf("api: %s: response has invalid presigned_url", prepareRoute)
	}
	header, err := c.putFile(ctx, prepared.PresignedURL, contentType, data, c.http.Timeout)
	if err != nil {
		return MediaImage{}, fmt.Errorf("api: upload media image: %w", err)
	}
	etag := strings.Trim(header.Get("ETag"), `"`)
	if etag == "" {
		return MediaImage{}, errors.New("api: upload media image: upload response has no ETag")
	}
	complete := struct {
		UploadID string `json:"upload_id"`
		MD5      string `json:"md5"`
	}{prepared.UploadID, etag}
	resp, err := callJSON[wireMediaImage](ctx, c, complete, completeRoute)
	if err != nil {
		return MediaImage{}, err
	}
	if resp.ImageID == "" || resp.URL == "" {
		return MediaImage{}, fmt.Errorf("api: %s: response has no image_id or url", completeRoute)
	}
	uploaded := resp.mediaImage()
	uploaded.FileName = fileName
	return uploaded, nil
}

// ListMediaImages 返回素材管理里的一页图片，对应 GET /v2/media-images。
func (c *Client) ListMediaImages(ctx context.Context, cursor string) (MediaImagePage, error) {
	var rest struct {
		Total uintOrString `json:"total"`
	}
	wire, err := list[wireMediaImage](ctx, c, cursor, 0, "images", &rest, "GET /v2/media-images")
	if err != nil {
		return MediaImagePage{}, err
	}
	page := MediaImagePage{Page: Page[MediaImage]{NextCursor: wire.NextCursor}, Total: int(rest.Total)}
	for _, w := range wire.Items {
		page.Items = append(page.Items, w.mediaImage())
	}
	return page, nil
}

// DeleteMediaImage 删除素材管理里的一张图片，对应 DELETE /v2/media-images/{image_id}/delete，imageID 是 [MediaImage] 的 ID。
func (c *Client) DeleteMediaImage(ctx context.Context, imageID string) error {
	return callNoBody(ctx, c, nil, "DELETE /v2/media-images/{image_id}/delete", imageID)
}
