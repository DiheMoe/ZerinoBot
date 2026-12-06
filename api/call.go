package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Page 是列表接口返回的一页，首次传空游标，后续传上一页的 NextCursor，为空表示结束，limit 为 0 时由平台决定每页条数。
// 平台返回与入参相同的 NextCursor 时返回错误以防止死循环。
type Page[T any] struct {
	Items      []T
	NextCursor string
}

type argError struct {
	route, reason string
	cause         error
}

func (e *argError) Error() string { return "api: " + e.route + ": " + e.reason }

func (e *argError) Unwrap() []error {
	if e.cause == nil {
		return []error{ErrInvalid}
	}
	return []error{ErrInvalid, e.cause}
}

func invalid(route, reason string) error {
	return &argError{route: route, reason: reason}
}

func invalidBecause(route string, cause error) error {
	return &argError{route: route, reason: cause.Error(), cause: cause}
}

func checkIDs(route, key string, ids []string) error {
	if len(ids) == 0 {
		return invalid(route, key+" is empty")
	}
	for i, id := range ids {
		if id == "" {
			return invalid(route, fmt.Sprintf("%s[%d] is empty", key, i))
		}
	}
	return nil
}

// 拒绝 . 和 ..，避免 url.PathEscape 保留它们导致路径穿越。
func fillPath(route string, values ...string) (method, path string, err error) {
	method, template, _ := strings.Cut(route, " ")
	if method == "" || !strings.HasPrefix(template, "/") {
		panic("api: route " + route + " is not a method followed by a path")
	}
	var b strings.Builder
	rest := template
	for {
		before, after, found := strings.Cut(rest, "{")
		if strings.Contains(before, "}") {
			panic("api: route " + route + " has a } outside a placeholder")
		}
		b.WriteString(before)
		if !found {
			break
		}
		name, after, closed := strings.Cut(after, "}")
		if !closed || name == "" {
			panic("api: route " + route + " has a malformed placeholder")
		}
		if len(values) == 0 {
			panic("api: route " + route + " has more placeholders than values")
		}
		v := values[0]
		switch v {
		case "":
			return "", "", invalid(route, name+" is empty")
		case ".", "..":
			return "", "", invalid(route, name+" is "+strconv.Quote(v))
		}
		b.WriteString(url.PathEscape(v))
		values, rest = values[1:], after
	}
	if len(values) != 0 {
		panic("api: route " + route + " has fewer placeholders than values")
	}
	return method, b.String(), nil
}

func callNoBody(ctx context.Context, c *Client, body any, route string, values ...string) error {
	method, path, err := fillPath(route, values...)
	if err != nil {
		return err
	}
	_, err = c.do(ctx, route, method, path, body)
	return err
}

func callJSON[T any](ctx context.Context, c *Client, body any, route string, values ...string) (T, error) {
	var zero T
	method, path, err := fillPath(route, values...)
	if err != nil {
		return zero, err
	}
	raw, err := readBody(ctx, c, body, route, method, path)
	if err != nil {
		return zero, err
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, decodeError(route, "response", err)
	}
	return out, nil
}

func list[T any](ctx context.Context, c *Client, cursor string, limit int, key string, extra any, route string, values ...string) (Page[T], error) {
	method, path, err := fillPath(route, values...)
	if err != nil {
		return Page[T]{}, err
	}
	raw, err := readBody(ctx, c, nil, route, method, pageQuery(path, cursor, limit))
	if err != nil {
		return Page[T]{}, err
	}
	resp, err := objectFields(raw)
	if err != nil {
		return Page[T]{}, decodeError(route, "response", err)
	}
	items, ok := resp[key]
	if !ok {
		return Page[T]{}, fmt.Errorf("api: %s: response has no %s", route, key)
	}
	var page Page[T]
	if err := json.Unmarshal(items, &page.Items); err != nil {
		return Page[T]{}, decodeError(route, key, err)
	}
	if next, ok := resp["next_cursor"]; ok {
		if err := json.Unmarshal(next, &page.NextCursor); err != nil {
			return Page[T]{}, decodeError(route, "next_cursor", err)
		}
	}
	if extra != nil {
		if err := json.Unmarshal(raw, extra); err != nil {
			return Page[T]{}, decodeError(route, "response", err)
		}
	}
	if err := checkCursor(route, cursor, page.NextCursor); err != nil {
		return Page[T]{}, err
	}
	return page, nil
}

func readBody(ctx context.Context, c *Client, body any, route, method, path string) ([]byte, error) {
	raw, err := c.do(ctx, route, method, path, body)
	if err != nil {
		return nil, err
	}
	if s := string(bytes.TrimSpace(raw)); s == "" || s == "null" {
		return nil, fmt.Errorf("api: %s: response body is empty or null", route)
	}
	return raw, nil
}

type fields map[string]json.RawMessage

func objectFields(data []byte) (fields, error) {
	var f fields
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	return f, nil
}

func sendLenient(ctx context.Context, c *Client, body any, route string, values ...string) (fields, error) {
	method, path, err := fillPath(route, values...)
	if err != nil {
		return nil, err
	}
	data, err := c.do(ctx, route, method, path, body)
	if err != nil {
		return nil, err
	}
	f, _ := objectFields(data)
	return f, nil
}

func field[T any](f fields, key string) T {
	var v T
	if raw, ok := f[key]; ok && json.Unmarshal(raw, &v) == nil {
		return v
	}
	var zero T
	return zero
}

func decodeError(route, what string, err error) error {
	if te, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		at := ""
		if te.Field != "" {
			at = " at " + te.Field
		}
		return fmt.Errorf("api: %s: decode %s: unexpected JSON %s%s", route, what, te.Value, at)
	}
	return fmt.Errorf("api: %s: decode %s: %w", route, what, err)
}

func pageQuery(path, cursor string, limit int) string {
	q := url.Values{}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if limit != 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

func checkCursor(route, sent, next string) error {
	if sent != "" && next == sent {
		return fmt.Errorf("api: %s: platform returned the cursor it was given", route)
	}
	return nil
}

var beijing = time.FixedZone("UTC+8", 8*60*60)

func requestTime(t time.Time) time.Time {
	return t.In(beijing).Truncate(time.Second)
}

// Time 是平台响应里的 RFC 3339 时间，解码后统一为 UTC，缺省、null 或空串为零值，其余非法格式返回错误。
type Time struct{ time.Time }

// UnmarshalJSON 按 [Time] 的规则解码 b。
func (t *Time) UnmarshalJSON(b []byte) error {
	if string(b) == `""` {
		t.Time = time.Time{}
		return nil
	}
	var v time.Time
	if err := v.UnmarshalJSON(b); err != nil {
		return fmt.Errorf("time %s is not an RFC 3339 string", b)
	}
	t.Time = v.UTC()
	return nil
}

// uintOrString 解码平台可能以数字或十进制字符串返回的非负整数。
type uintOrString int64

func (n *uintOrString) UnmarshalJSON(b []byte) error {
	s := string(b)
	if s == "null" {
		return nil
	}
	if len(s) >= 2 && s[0] == '"' {
		s = s[1 : len(s)-1]
	}
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return fmt.Errorf("%s is not a non-negative 64-bit integer", b)
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return fmt.Errorf("%s is not a non-negative 64-bit integer", b)
	}
	*n = uintOrString(v)
	return nil
}

func durationOf(n int64, unit time.Duration) time.Duration {
	if n <= 0 {
		return 0
	}
	if n > math.MaxInt64/int64(unit) {
		return math.MaxInt64
	}
	return time.Duration(n) * unit
}
