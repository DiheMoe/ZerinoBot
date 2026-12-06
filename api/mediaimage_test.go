package api

import (
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"
)

type imagePlatform struct {
	prepare     string
	put         func() *http.Response
	complete    string
	contentType string
}

func (p *imagePlatform) handle(r *http.Request, _ string) *http.Response {
	switch {
	case r.URL.Host == "cos.test":
		p.contentType = r.Header.Get("Content-Type")
		return p.put()
	case r.URL.Path == "/v2/media-images/prepare":
		return respond(http.StatusOK, p.prepare)
	case r.URL.Path == "/v2/media-images/complete":
		return respond(http.StatusOK, p.complete)
	}
	return respond(http.StatusNotFound, "")
}

func etagOK(etag string) func() *http.Response {
	return func() *http.Response {
		resp := respond(http.StatusOK, "")
		resp.Header.Set("ETag", etag)
		return resp
	}
}

var catPNG = MediaImageUpload{FileName: "cat.png", ContentType: "image/png", Data: []byte("hello")}

const (
	imagePrepared = `{"upload_id":"img-up-1","presigned_url":"https://cos.test/img-up-1","expires_in":3600}`
	helloMD5      = "5d41402abc4b2a76b9719d911017c592"
)

func TestUploadMediaImage(t *testing.T) {
	p := &imagePlatform{prepare: imagePrepared, put: etagOK(`"` + helloMD5 + `"`), complete: golden(t, "v2_media-images_complete.post.measured.json")}
	c, f := newTestClient(tokenOK(p.handle))
	img, err := c.UploadMediaImage(t.Context(), catPNG)
	if err != nil {
		t.Fatal(err)
	}
	want := MediaImage{
		ID:       "1234567890_637139d5d26f188d",
		URL:      "qqbot-media://image/v1/exampleExampleExample",
		FileName: "cat.png",
		PreviewURL: "https://qqbot-file-upload-1251316161.cos.accelerate.myqcloud.com/robot_upload/1234567890/upload_3_3/part_1" +
			"?q-sign-algorithm=sha1&q-signature=0000",
		TTL: 90 * 24 * time.Hour,
	}
	if img != want {
		t.Fatalf("MediaImage = %+v\nwant %+v", img, want)
	}
	if p.contentType != "image/png" {
		t.Fatalf("Content-Type of the PUT = %q, want image/png", p.contentType)
	}
	wantReqs := []recorded{
		{method: http.MethodPost,
			url:  testBaseURL + "/v2/media-images/prepare",
			auth: "QQBot tok",
			body: `{"file_name":"cat.png","file_size":5` +
				`,"content_type":"image/png"` +
				`,"md5":"5d41402abc4b2a76b9719d911017c592","sha1":"aaf4c61ddcc5e8a2dabede0f3b482cd9aea9434d"}`,
		},
		{http.MethodPut, "https://cos.test/img-up-1", "", "hello"},
		{http.MethodPost, testBaseURL + "/v2/media-images/complete", "QQBot tok", `{"upload_id":"img-up-1","md5":"5d41402abc4b2a76b9719d911017c592"}`},
	}
	if got := f.apiRequests(); !slices.Equal(got, wantReqs) {
		t.Fatalf("requests = %+v\nwant %+v", got, wantReqs)
	}
}

func TestListMediaImages(t *testing.T) {
	c, _ := okClient(golden(t, "v2_media-images.get.measured.json"))
	page, err := c.ListMediaImages(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	want := MediaImagePage{
		Page: Page[MediaImage]{Items: []MediaImage{{
			ID:       "1234567890_637139d5d26f188d",
			URL:      "qqbot-media://image/v1/exampleExampleExample",
			FileName: "probe-1796189067.png",
			PreviewURL: "https://qqbot-file-upload-1251316161.cos.accelerate.myqcloud.com/robot_upload/1234567890/upload_3_3/part_1" +
				"?q-sign-algorithm=sha1&q-signature=0000",
			CreatedAt: Time{time.Unix(1796189067, 0).UTC()},
			ExpireAt:  Time{time.Unix(1803965067, 0).UTC()},
		}}},
		Total: 1,
	}
	if !reflect.DeepEqual(page, want) {
		t.Fatalf("page = %+v\nwant %+v", page, want)
	}
}
