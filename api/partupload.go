package api

import (
	"bytes"
	"cmp"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DiheMoe/ZerinoBot/message"
)

// md5_10m 为文件前 10002432 字节的 MD5。
const md510MSize = 10002432

type fileDigest struct {
	md5    string
	sha1   string
	md510M string
}

func digestFile(ctx context.Context, r io.ReaderAt, size int64) (fileDigest, error) {
	whole, sum1, head := md5.New(), sha1.New(), md5.New()
	headSize := min(size, md510MSize)
	if err := readSection(ctx, io.MultiWriter(whole, sum1, head), r, 0, headSize); err != nil {
		return fileDigest{}, err
	}
	if err := readSection(ctx, io.MultiWriter(whole, sum1), r, headSize, size-headSize); err != nil {
		return fileDigest{}, err
	}
	return fileDigest{
		md5:    hex.EncodeToString(whole.Sum(nil)),
		sha1:   hex.EncodeToString(sum1.Sum(nil)),
		md510M: hex.EncodeToString(head.Sum(nil)),
	}, nil
}

func readSection(ctx context.Context, w io.Writer, r io.ReaderAt, off, n int64) error {
	copied, err := io.Copy(w, ctxReader{ctx, io.NewSectionReader(r, off, n)})
	if err != nil {
		return fmt.Errorf("read file: %w", err)
	}
	if copied < n {
		return fmt.Errorf("read file: file ends after %d bytes, want %d: %w", off+copied, off+n, io.ErrUnexpectedEOF)
	}
	return nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

const (
	defaultPartConcurrency  = 1
	defaultPartRetryTimeout = 300 * time.Second
	defaultPartRetryDelay   = time.Second
)

const maxPartRetryTimeout = 15 * time.Minute

const (
	maxPartConcurrency = 8
	maxPartBlockSize   = 64 << 20
)

type uploadPlan struct {
	uploadID     string
	parts        []filePart
	concurrency  int
	retryTimeout time.Duration
	retryDelay   time.Duration
}

type filePart struct {
	index int
	off   int64
	size  int64
	url   string
}

type wirePrepare struct {
	FileType message.MediaKind `json:"file_type"`
	FileSize string            `json:"file_size"` // 官方文档规定是十进制数字的字符串
	FileName string            `json:"file_name"`
	MD5      string            `json:"md5"`
	SHA1     string            `json:"sha1"`
	MD510M   string            `json:"md5_10m"`
}

type wirePrepared struct {
	UploadID     string     `json:"upload_id"`
	BlockSize    string     `json:"block_size"`
	Parts        []wirePart `json:"parts"`
	UploadConfig struct {
		Concurrency  int `json:"concurrency"`
		RetryTimeout int `json:"retry_timeout"`
		RetryDelay   int `json:"retry_delay"`
	} `json:"upload_config"`
}

type wirePart struct {
	Index        int    `json:"index"`
	PresignedURL string `json:"presigned_url"`
}

type wirePartFinish struct {
	UploadID  string `json:"upload_id"`
	PartIndex int    `json:"part_index"`
	BlockSize string `json:"block_size"`
	MD5       string `json:"md5"`
}

func (c *Client) uploadInParts(ctx context.Context, r uploadRoutes, openID string, m *message.Media) (string, error) {
	digest, err := digestFile(ctx, m.Reader, m.Size)
	if err != nil {
		return "", fmt.Errorf("api: %s: %w", r.prepare, err)
	}
	prepare := wirePrepare{
		FileType: m.Kind,
		FileSize: strconv.FormatInt(m.Size, 10),
		FileName: m.FileName,
		MD5:      digest.md5,
		SHA1:     digest.sha1,
		MD510M:   digest.md510M,
	}
	resp, err := callJSON[wirePrepared](ctx, c, prepare, r.prepare, openID)
	if err != nil {
		return "", err
	}
	plan, err := resp.plan(m.Size)
	if err != nil {
		return "", fmt.Errorf("api: %s: %w", r.prepare, err)
	}
	if err := c.uploadParts(ctx, r.partFinish, openID, m.Reader, plan); err != nil {
		return "", err
	}
	return plan.uploadID, nil
}

func (w *wirePrepared) plan(size int64) (uploadPlan, error) {
	if w.UploadID == "" {
		return uploadPlan{}, errors.New("response has no upload_id")
	}
	blockSize, err := strconv.ParseInt(w.BlockSize, 10, 64)
	if err != nil || blockSize <= 0 {
		return uploadPlan{}, fmt.Errorf("response has invalid block_size %q", w.BlockSize)
	}
	if blockSize > maxPartBlockSize {
		return uploadPlan{}, fmt.Errorf("response has block_size %d, more than the limit of %d bytes", blockSize, maxPartBlockSize)
	}
	if cfg := w.UploadConfig; cfg.Concurrency < 0 || cfg.RetryTimeout < 0 || cfg.RetryDelay < 0 {
		return uploadPlan{}, errors.New("response has a negative number in upload_config")
	}
	n := size / blockSize
	if size%blockSize != 0 {
		n++
	}
	if int64(len(w.Parts)) != n {
		return uploadPlan{}, fmt.Errorf("response has %d parts, want %d for %d bytes in blocks of %d bytes", len(w.Parts), n, size, blockSize)
	}
	sorted := slices.SortedFunc(slices.Values(w.Parts), func(a, b wirePart) int {
		return cmp.Compare(a.Index, b.Index)
	})
	parts := make([]filePart, n)
	for i, p := range sorted {
		if p.Index < 0 || p.Index != sorted[0].Index+i {
			return uploadPlan{}, fmt.Errorf("response has invalid part index %d, want consecutive indexes from 0 or more", p.Index)
		}
		if !validPresignedURL(p.PresignedURL) {
			return uploadPlan{}, fmt.Errorf("response has invalid presigned_url for part %d", p.Index)
		}
		off := int64(i) * blockSize
		parts[i] = filePart{index: p.Index, off: off, size: min(blockSize, size-off), url: p.PresignedURL}
	}
	plan := uploadPlan{
		uploadID:     w.UploadID,
		parts:        parts,
		concurrency:  defaultPartConcurrency,
		retryTimeout: min(configSeconds(w.UploadConfig.RetryTimeout, defaultPartRetryTimeout), maxPartRetryTimeout),
		retryDelay:   configSeconds(w.UploadConfig.RetryDelay, defaultPartRetryDelay),
	}
	if n := w.UploadConfig.Concurrency; n > 0 {
		plan.concurrency = min(n, maxPartConcurrency)
	}
	return plan, nil
}

func configSeconds(n int, def time.Duration) time.Duration {
	if n <= 0 {
		return def
	}
	return durationOf(int64(n), time.Second)
}

func (c *Client) uploadParts(ctx context.Context, finishRoute, openID string, r io.ReaderAt, plan uploadPlan) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	todo := make(chan filePart, len(plan.parts))
	for _, p := range plan.parts {
		todo <- p
	}
	close(todo)
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		first error
	)
	for range min(plan.concurrency, len(plan.parts)) {
		wg.Go(func() {
			for p := range todo {
				if err := c.uploadPart(ctx, finishRoute, openID, r, plan, p); err != nil {
					mu.Lock()
					if first == nil {
						first = err
					}
					mu.Unlock()
					cancel()
					return
				}
			}
		})
	}
	wg.Wait()
	return first
}

func (c *Client) uploadPart(ctx context.Context, finishRoute, openID string, r io.ReaderAt, plan uploadPlan, p filePart) error {
	data, err := readPart(ctx, r, p)
	if err != nil {
		return fmt.Errorf("api: upload part %d: %w", p.index, err)
	}
	sum := md5.Sum(data)
	finish := wirePartFinish{
		UploadID:  plan.uploadID,
		PartIndex: p.index,
		BlockSize: strconv.FormatInt(p.size, 10),
		MD5:       hex.EncodeToString(sum[:]),
	}
	deadline := time.Now().Add(plan.retryTimeout)
	var last error
	err = retryUntil(ctx, deadline, plan.retryDelay, func() error {
		putCtx, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		_, err := c.putFile(putCtx, p.url, "", data, 0)
		if err != nil && ctx.Err() == nil && putCtx.Err() != nil {
			// 文件分片超时而非调用方 ctx 超时，返回上次真实失败或非 DeadlineExceeded 错误。
			if last != nil {
				return last
			}
			return fmt.Errorf("did not finish within the retry timeout of %v", plan.retryTimeout)
		}
		last = err
		return err
	})
	if err != nil {
		return fmt.Errorf("api: upload part %d: %w", p.index, err)
	}
	return retryUntil(ctx, time.Now().Add(plan.retryTimeout), plan.retryDelay, func() error {
		return callNoBody(ctx, c, finish, finishRoute, openID)
	})
}

// 预分配精确大小，避免 bytes.Buffer 读满时为探测 EOF 翻倍扩容。
func readPart(ctx context.Context, r io.ReaderAt, p filePart) ([]byte, error) {
	data := make([]byte, p.size)
	n, err := io.ReadFull(ctxReader{ctx, io.NewSectionReader(r, p.off, p.size)}, data)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, fmt.Errorf("read file: file ends after %d bytes, want %d: %w", p.off+int64(n), p.off+p.size, io.ErrUnexpectedEOF)
	}
	if err != nil {
		return nil, fmt.Errorf("read file: %w", err)
	}
	return data, nil
}

func validPresignedURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

func (c *Client) putFile(ctx context.Context, u, contentType string, data []byte, timeout time.Duration) (http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(data))
	if err != nil {
		return nil, withoutQuery(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	// PUT 始终禁止重定向，防止 302 转为 GET 后返回 200 误判上传成功。
	client := *c.http
	client.CheckRedirect = noRedirect
	client.Timeout = timeout
	resp, err := client.Do(req)
	if err != nil {
		return nil, withoutQuery(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		excerpt := body[:min(len(body), storageErrorBodySize)]
		return nil, &StorageError{HTTPStatus: resp.StatusCode, Body: strings.TrimSpace(strings.ToValidUTF8(string(excerpt), ""))}
	}
	return resp.Header, nil
}

// 剥离预签名 URL 中的查询参数，防止签名泄露进日志。
func withoutQuery(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	short := ""
	if u, perr := url.Parse(ue.URL); perr == nil {
		short = (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
	}
	return &url.Error{Op: ue.Op, URL: short, Err: ue.Err}
}

const storageErrorBodySize = 200

// StorageError 表示对象存储对上传 PUT 返回了非 2xx 状态码，其状态码独立于 OpenAPI 的 [Error]。
type StorageError struct {
	HTTPStatus int
	Body       string // 响应体前 200 字节摘录，仅供排查
}

// Error 返回存储服务器的 HTTP 状态码和 Body。
func (e *StorageError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("storage server responded with http %d", e.HTTPStatus)
	}
	return fmt.Sprintf("storage server responded with http %d: %s", e.HTTPStatus, e.Body)
}

func retryUntil(ctx context.Context, deadline time.Time, delay time.Duration, f func() error) error {
	for {
		err := f()
		if err == nil || !retryablePart(err) || !time.Now().Add(delay).Before(deadline) {
			return err
		}
		if err := sleep(ctx, delay); err != nil {
			return err
		}
	}
}

func retryablePart(err error) bool {
	var se *StorageError
	if errors.As(err, &se) {
		return se.HTTPStatus >= 500
	}
	return retryable(err)
}
