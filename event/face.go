package event

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
)

const facePrefix = "<faceType="

// Face 是消息正文中的 QQ 表情（按实测的 <faceType=...,faceId="...",ext="..."> 格式解析）。
type Face struct {
	Type int
	ID   string
	Text string // ext 解码出的表情名称
	Raw  string // 正文中的原始标记
}

// Faces 按出现顺序返回 content 中的全部 QQ 表情。
func Faces(content string) []Face {
	var faces []Face
	for {
		start, end, ok := nextFace(content)
		if !ok {
			return faces
		}
		faces = append(faces, parseFace(content[start:end]))
		content = content[end:]
	}
}

// ReplaceFaces 用 f 的返回值替换 content 中的每个 QQ 表情标记。
func ReplaceFaces(content string, f func(Face) string) string {
	start, end, ok := nextFace(content)
	if !ok {
		return content
	}
	var b strings.Builder
	for ok {
		b.WriteString(content[:start])
		b.WriteString(f(parseFace(content[start:end])))
		content = content[end:]
		start, end, ok = nextFace(content)
	}
	b.WriteString(content)
	return b.String()
}

func nextFace(s string) (start, end int, ok bool) {
	offset := 0
	for {
		i := strings.Index(s[offset:], facePrefix)
		if i < 0 {
			return 0, 0, false
		}
		start = offset + i
		j := strings.IndexAny(s[start+1:], "<>")
		if j < 0 {
			return 0, 0, false
		}
		if s[start+1+j] == '>' {
			return start, start + j + 2, true
		}
		offset = start + 1 + j
	}
}

func parseFace(raw string) Face {
	face := Face{Raw: raw}
	for attr := range strings.SplitSeq(raw[1:len(raw)-1], ",") {
		key, value, ok := strings.Cut(attr, "=")
		if !ok {
			continue
		}
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = value[1 : len(value)-1]
		}
		switch key {
		case "faceType":
			face.Type = 0
			if n, err := strconv.Atoi(value); err == nil {
				face.Type = n
			}
		case "faceId":
			face.ID = value
		case "ext":
			face.Text = faceText(value)
		}
	}
	return face
}

func faceText(ext string) string {
	data, err := base64.StdEncoding.DecodeString(ext)
	if err != nil {
		return ""
	}
	var v struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(data, &v) != nil {
		return ""
	}
	return v.Text
}
