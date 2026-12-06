package api_test

import (
	"context"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"slices"

	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/message"
)

// 在事件处理之外发送主动消息，例如在定时任务里。
func ExampleClient_SendC2CMessage() {
	c := api.NewClient("app-id", "app-secret", api.WithBaseURL(api.SandboxBaseURL))
	_, err := c.SendC2CMessage(context.Background(), "user-openid", api.MessageRequest{
		Message: message.Text("早上好"),
	})
	if err != nil {
		log.Print(err)
	}
}

// 用 Do 解码 zerino 未建模的平台字段。
func ExampleClient_Do() {
	c := api.NewClient("app-id", "app-secret")
	var me map[string]any
	if err := c.Do(context.Background(), http.MethodGet, "/users/@me", nil, &me); err != nil {
		log.Print(err)
		return
	}
	for _, key := range slices.Sorted(maps.Keys(me)) {
		log.Printf("%s = %v", key, me[key])
	}
}

// 在事件处理之外发送单聊流式消息。
func ExampleClient_NewC2CStream() {
	ctx := context.Background()
	c := api.NewClient("app-id", "app-secret")
	s, err := c.NewC2CStream("user-openid", api.StreamOptions{
		ContentType: api.StreamMarkdown,
		MsgID:       "user-message-id",
		MsgSeq:      1,
	})
	if err != nil {
		log.Print(err)
		return
	}
	for _, delta := range []string{"今天", "天气", "不错。"} {
		if err := s.Write(ctx, delta); err != nil {
			// 这段文字会留在正文里，下一次 Write 或 Finish 一并重发。
			log.Print(err)
		}
	}
	if _, err := s.Finish(ctx); err != nil {
		log.Print(err)
	}
}

// 在事件处理之外，用分片上传向单聊用户发送本地视频。
func ExampleClient_UploadC2CMedia() {
	ctx := context.Background()
	c := api.NewClient("app-id", "app-secret")
	f, err := os.Open("intro.mp4")
	if err != nil {
		log.Print(err)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		log.Print(err)
		return
	}
	up, err := c.UploadC2CMedia(ctx, "user-openid", api.MediaUpload{Media: message.Media{
		Kind:     message.KindVideo,
		FileName: info.Name(),
		Reader:   f,
		Size:     info.Size(),
	}})
	if err != nil {
		log.Print(err)
		return
	}
	_, err = c.SendC2CMessage(ctx, "user-openid", api.MessageRequest{Message: message.Uploaded(up.FileInfo)})
	if err != nil {
		log.Print(err)
	}
}

// 上传图片到素材管理并在 Markdown 消息里引用。
func ExampleClient_UploadMediaImage() {
	ctx := context.Background()
	c := api.NewClient("app-id", "app-secret")
	data, err := os.ReadFile("cat.png")
	if err != nil {
		log.Print(err)
		return
	}
	img, err := c.UploadMediaImage(ctx, api.MediaImageUpload{FileName: "cat.png", ContentType: "image/png", Data: data})
	if err != nil {
		log.Print(err)
		return
	}
	m := message.Markdown("![猫 #200px #200px](" + img.URL + ")")
	if _, err := c.SendC2CMessage(ctx, "user-openid", api.MessageRequest{Message: m}); err != nil {
		log.Print(err)
	}
}

// 计算回调地址验证请求的签名。
func ExampleClient_Sign() {
	c := api.NewClient("11111111", "DG5g3B4j9X2KOErG")
	fmt.Println(c.Sign("1725442341", []byte("Arq0D5A61EgUu4OxUvOp")))
	// Output: 87befc99c42c651b3aac0278e71ada338433ae26fcb24307bdc5ad38c1adc2d01bcfcadc0842edac85e85205028a1132afe09280305f13aa6909ffc2d652c706
}
