package main

import (
	"context"
	"sync"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/message"
)

const expiryMargin = 30 * time.Second

// mediaCache 按群或单聊缓存已上传图片的 file_info，并发安全。
type mediaCache struct {
	mu      sync.Mutex
	entries map[string]cachedMedia
}

type cachedMedia struct {
	fileInfo string
	expires  time.Time
}

func newMediaCache() *mediaCache {
	return &mediaCache{entries: make(map[string]cachedMedia)}
}

func (mc *mediaCache) sendImage(c *zerino.Ctx, url string) error {
	target, upload, ok := uploaderOf(c)
	if !ok {
		return zerino.ErrNoChat
	}
	key := target + " " + url
	fileInfo, cached := mc.get(key)
	if !cached {
		media, err := upload(c, api.MediaUpload{Media: message.Media{Kind: message.KindImage, URL: url}})
		if err != nil {
			return err
		}
		mc.put(key, media)
		fileInfo = media.FileInfo
	}
	_, err := c.ReplyMessage(message.Uploaded(fileInfo))
	if err != nil && cached {
		mc.remove(key, fileInfo)
	}
	return err
}

func (mc *mediaCache) get(key string) (string, bool) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	e, ok := mc.entries[key]
	if !ok || (!e.expires.IsZero() && time.Now().After(e.expires)) {
		return "", false
	}
	return e.fileInfo, true
}

func (mc *mediaCache) remove(key, fileInfo string) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if mc.entries[key].fileInfo == fileInfo {
		delete(mc.entries, key)
	}
}

func (mc *mediaCache) put(key string, m api.UploadedMedia) {
	var expires time.Time
	if m.TTL > 0 {
		if m.TTL <= expiryMargin {
			return
		}
		expires = time.Now().Add(m.TTL - expiryMargin)
	}
	now := time.Now()
	mc.mu.Lock()
	defer mc.mu.Unlock()
	for k, e := range mc.entries {
		if !e.expires.IsZero() && now.After(e.expires) {
			delete(mc.entries, k)
		}
	}
	mc.entries[key] = cachedMedia{fileInfo: m.FileInfo, expires: expires}
}

type uploadFunc func(context.Context, api.MediaUpload) (api.UploadedMedia, error)

func uploaderOf(c *zerino.Ctx) (target string, upload uploadFunc, ok bool) {
	o := c.Origin()
	if o.GroupOpenID != "" {
		return "group:" + o.GroupOpenID, func(ctx context.Context, r api.MediaUpload) (api.UploadedMedia, error) {
			return c.API().UploadGroupMedia(ctx, o.GroupOpenID, r)
		}, true
	}
	if o.UserOpenID != "" {
		return "user:" + o.UserOpenID, func(ctx context.Context, r api.MediaUpload) (api.UploadedMedia, error) {
			return c.API().UploadC2CMedia(ctx, o.UserOpenID, r)
		}, true
	}
	return "", nil, false
}
