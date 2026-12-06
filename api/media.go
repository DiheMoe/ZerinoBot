package api

import (
	"context"
	"fmt"
	"time"

	"github.com/DiheMoe/ZerinoBot/message"
)

// MediaUpload 是上传富媒体的参数，文件来源规则见 [message.Media]。
//
// 分片上传时并发调用 Reader.ReadAt（最多 8 并发、单块上限 64 MB，峰值内存约 512 MB），上传期间文件内容不能改变。
// 每个文件分片的 PUT 与完成通知各自按平台返回的重试参数（默认间隔 1 秒、总时限 300 秒，上限 15 分钟）重试网络错误与 5xx，存储服务器错误可用 errors.As 取出 [*StorageError]。
// PUT 不受 http.Client 超时限制，控制总上传时长请为 ctx 设置期限。
type MediaUpload struct {
	Media message.Media

	// SendDirectly 为 true 时上传后立即作为主动消息发出（不自动重试），群内无权限返回错误码 40034105。
	SendDirectly bool
}

// UploadedMedia 是富媒体上传结果。
type UploadedMedia struct {
	FileUUID string
	FileInfo string        // 填进 [message.Media] 的 FileInfo，SendDirectly 为 true 时可能为空
	TTL      time.Duration // 0 表示长期有效
	RawURL   string        // 预签名下载链接，勿写入日志
	MsgID    string        // SendDirectly 为 true 时平台返回的消息 ID
}

type wireUpload struct {
	FileType   message.MediaKind `json:"file_type"`
	URL        string            `json:"url,omitempty"`
	SrvSendMsg bool              `json:"srv_send_msg"`
	FileName   string            `json:"file_name,omitempty"`
	FileData   []byte            `json:"file_data,omitempty"`
	UploadID   string            `json:"upload_id,omitempty"`
}

// UploadGroupMedia 上传群富媒体文件，对应 POST /v2/groups/{group_openid}/files。
// req.Media 非法或已上传时返回满足 errors.Is(err, message.ErrInvalid) 的错误。
func (c *Client) UploadGroupMedia(ctx context.Context, groupOpenID string, req MediaUpload) (UploadedMedia, error) {
	return c.upload(ctx, groupUpload, groupOpenID, req)
}

// UploadC2CMedia 上传单聊富媒体文件，对应 POST /v2/users/{user_openid}/files，约定同 [Client.UploadGroupMedia]。
func (c *Client) UploadC2CMedia(ctx context.Context, userOpenID string, req MediaUpload) (UploadedMedia, error) {
	return c.upload(ctx, c2cUpload, userOpenID, req)
}

type uploadRoutes struct{ files, prepare, partFinish string }

var (
	groupUpload = uploadRoutes{
		files:      "POST /v2/groups/{group_openid}/files",
		prepare:    "POST /v2/groups/{group_id}/upload_prepare",
		partFinish: "POST /v2/groups/{group_id}/upload_part_finish",
	}
	c2cUpload = uploadRoutes{
		files:      "POST /v2/users/{user_openid}/files",
		prepare:    "POST /v2/users/{user_id}/upload_prepare",
		partFinish: "POST /v2/users/{user_id}/upload_part_finish",
	}
)

func (c *Client) upload(ctx context.Context, r uploadRoutes, openID string, req MediaUpload) (UploadedMedia, error) {
	method, path, err := fillPath(r.files, openID)
	if err != nil {
		return UploadedMedia{}, err
	}
	m := &req.Media
	if m.FileInfo != "" {
		return UploadedMedia{}, invalidBecause(r.files, fmt.Errorf("%w: media is already uploaded", message.ErrInvalid))
	}
	if err := m.Validate(); err != nil {
		return UploadedMedia{}, invalidBecause(r.files, err)
	}
	w := wireUpload{FileType: m.Kind, URL: m.URL, SrvSendMsg: req.SendDirectly, FileName: m.FileName, FileData: m.Data}
	if m.Reader != nil {
		id, err := c.uploadInParts(ctx, r, openID, m)
		if err != nil {
			return UploadedMedia{}, err
		}
		w.UploadID = id
	}
	data, err := c.do(ctx, r.files, method, path, w)
	if err != nil {
		return UploadedMedia{}, err
	}
	f, _ := objectFields(data)
	up := UploadedMedia{
		FileUUID: field[string](f, "file_uuid"),
		FileInfo: field[string](f, "file_info"),
		TTL:      durationOf(int64(field[uintOrString](f, "ttl")), time.Second),
		RawURL:   field[string](f, "raw_url"),
		MsgID:    field[string](f, "id"),
	}
	if !req.SendDirectly && up.FileInfo == "" {
		return UploadedMedia{}, fmt.Errorf("api: %s: response has no file_info", r.files)
	}
	return up, nil
}
