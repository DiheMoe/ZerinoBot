package api

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

func TestFillPath(t *testing.T) {
	const member = "GET /v2/groups/{group_openid}/members/{member_openid}"
	tests := []struct {
		name       string
		route      string
		values     []string
		wantMethod string
		wantPath   string
		wantErr    string // 为空表示不返回错误
	}{
		{"values are escaped", member, []string{"g/1", "m?x=y#z %"}, "GET", "/v2/groups/g%2F1/members/m%3Fx=y%23z%20%25", ""},
		{"first value empty", member, []string{"", "m1"}, "", "", "api: " + member + ": group_openid is empty"},
		{"value is two dots", member, []string{"..", "m1"}, "", "", "api: " + member + `: group_openid is ".."`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			method, path, err := fillPath(tt.route, tt.values...)
			if tt.wantErr != "" {
				if !errors.Is(err, ErrInvalid) || err.Error() != tt.wantErr || method != "" || path != "" {
					t.Fatalf("fillPath = %q, %q, %v, want error %q matching ErrInvalid", method, path, err, tt.wantErr)
				}
				return
			}
			if err != nil || method != tt.wantMethod || path != tt.wantPath {
				t.Fatalf("fillPath = %q, %q, %v, want %q, %q", method, path, err, tt.wantMethod, tt.wantPath)
			}
		})
	}
}

func TestList(t *testing.T) {
	const (
		route   = "GET /v2/groups/{group_openid}/members"
		members = testBaseURL + "/v2/groups/g1/members"
	)
	tests := []struct {
		name    string
		group   string
		cursor  string
		limit   int
		body    string
		wantURL string
		want    Page[string]
		wantErr string // 错误信息，为空表示不返回错误
	}{
		{"first page", "g1", "", 0, `{"members":["a","b"],"next_cursor":"c2"}`, members, Page[string]{Items: []string{"a", "b"}, NextCursor: "c2"}, ""},
		{
			"cursor, limit and path value are escaped", "g/1", "c/2 &", 20, `{"members":[],"next_cursor":""}`,
			testBaseURL + "/v2/groups/g%2F1/members?cursor=c%2F2+%26&limit=20", Page[string]{Items: []string{}}, "",
		},
		{"no next_cursor", "g1", "", 0, `{"members":["a"]}`, members, Page[string]{Items: []string{"a"}}, ""},
		{"missing item array", "g1", "c1", 0, `{"next_cursor":""}`, members + "?cursor=c1", Page[string]{}, "api: " + route + ": response has no members"},
		{
			name:    "platform echoes the cursor",
			group:   "g1",
			cursor:  "c1",
			limit:   0,
			body:    `{"members":["a"],"next_cursor":"c1"}`,
			wantURL: members + "?cursor=c1",
			want:    Page[string]{},
			wantErr: "api: " + route + ": platform returned the cursor it was given",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, f := okClient(tt.body)
			page, err := list[string](t.Context(), c, tt.cursor, tt.limit, "members", nil, route, tt.group)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("list error = %v, want nil", err)
				}
			} else if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("list error = %v, want %q", err, tt.wantErr)
			}
			if errors.Is(err, ErrInvalid) {
				t.Fatalf("errors.Is(%v, ErrInvalid) = true, want false", err)
			}
			if !reflect.DeepEqual(page, tt.want) {
				t.Fatalf("page = %#v, want %#v", page, tt.want)
			}
			var urls []string
			for _, r := range f.apiRequests() {
				urls = append(urls, r.url)
			}
			if want := []string{tt.wantURL}; !slices.Equal(urls, want) {
				t.Fatalf("requests = %q, want %q", urls, want)
			}
		})
	}
}
