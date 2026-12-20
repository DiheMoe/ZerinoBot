package zerino

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// routeIndex 为命令、完全匹配和前缀路由建索引，只用来筛出可能命中的候选，命中与否仍由路由自己的匹配函数判定。
// 下标均为路由在 routeTable.routes 中的位置，升序排列。
type routeIndex struct {
	// scan 是无法建索引、每个事件都要逐条检查的路由。
	scan []int32

	commands   map[string][]int32
	maxCommand int
	noSpace    prefixTrie // 打开了 AllowNoSpace 的命令路由，按命令名
	full       map[string][]int32
	maxFull    int
	prefixes   prefixTrie
}

func newRouteIndex(routes []route) routeIndex {
	var x routeIndex
	for i := range routes {
		id := int32(i)
		r := &routes[i]
		switch r.info.Kind {
		case RouteCommand:
			for _, name := range r.info.Patterns {
				x.commands = addIndex(x.commands, name, id)
				x.maxCommand = max(x.maxCommand, len(name))
				if r.noSpace {
					x.noSpace.insert(name, id)
				}
			}
		case RouteFullMatch:
			for _, s := range r.info.Patterns {
				x.full = addIndex(x.full, s, id)
				x.maxFull = max(x.maxFull, len(s))
			}
		case RoutePrefix:
			for _, p := range r.info.Patterns {
				x.prefixes.insert(p, id)
			}
		default:
			x.scan = append(x.scan, id)
		}
	}
	return x
}

func addIndex(m map[string][]int32, key string, id int32) map[string][]int32 {
	if m == nil {
		m = make(map[string][]int32)
	}
	if ids := m[key]; len(ids) == 0 || ids[len(ids)-1] != id {
		m[key] = append(ids, id)
	}
	return m
}

// commandRead 是消息去掉一个命令前缀后读出的命令，规则见 [Matcher.AllowNoSpace]。
type commandRead struct {
	name, args string
	noSpace    bool // 命令名后面直接接着参数
}

// candidates 把消息文本 text 在索引中命中的路由按位置升序、去重后追加到 dst，并按命令前缀的顺序把读出的命令追加到 reads。
func (x *routeIndex) candidates(dst []int32, reads []commandRead, commandPrefixes []string, text string) ([]int32, []commandRead) {
	if len(x.commands) > 0 {
		for _, p := range commandPrefixes {
			rest, ok := strings.CutPrefix(text, p)
			if !ok {
				continue
			}
			dst, reads = x.readCommand(dst, reads, rest)
		}
	}
	if len(x.full) > 0 && len(text) <= x.maxFull {
		dst = addCandidates(dst, x.full[text])
	}
	return x.prefixes.lookup(dst, text), reads
}

// readCommand 从去掉命令前缀的文本 s 读出命令追加到 reads，并把读出的命令名的路由加入 dst。
// 走到第二个分支时，命令名后面一定还有非空白的文字，否则这个命令名就是第一个词，第一个分支已经读出它。
func (x *routeIndex) readCommand(dst []int32, reads []commandRead, s string) ([]int32, []commandRead) {
	if name, ok := firstWord(s, x.maxCommand); ok {
		if ids := x.commands[name]; len(ids) > 0 {
			return addCandidates(dst, ids), append(reads, commandRead{name: name, args: strings.TrimSpace(s[len(name):])})
		}
	}
	if n, ids := x.noSpace.longest(s); n > 0 {
		return addCandidates(dst, ids), append(reads, commandRead{name: s[:n], args: strings.TrimSpace(s[n:]), noSpace: true})
	}
	return dst, reads
}

// firstWord 返回 s 开头到第一个空白字符之前的部分，长度超过 maxLen 时返回 false。
// 命令名不含空白，所以命令名后接空白或结尾当且仅当它等于去掉命令前缀后的第一个词。
// 只检查前 maxLen 字节附近，避免没有空白的长消息被整条扫描。
func firstWord(s string, maxLen int) (string, bool) {
	w := s
	if len(w) > maxLen+utf8.UTFMax {
		w = w[:maxLen+utf8.UTFMax]
	}
	if i := strings.IndexFunc(w, unicode.IsSpace); i >= 0 {
		return s[:i], i <= maxLen
	}
	return s, len(s) <= maxLen
}

// addCandidates 把升序的 ids 合并进升序的 dst 并去重，dst 通常只有几项。
func addCandidates(dst, ids []int32) []int32 {
	for _, id := range ids {
		if i, found := slices.BinarySearch(dst, id); !found {
			dst = slices.Insert(dst, i, id)
		}
	}
	return dst
}

// prefixTrie 是按字节建的前缀树，nodes[0] 为根。
type prefixTrie struct {
	nodes []trieNode
}

type trieNode struct {
	edges  []trieEdge // 按 b 升序
	routes []int32    // 前缀恰好在此结束的路由
}

type trieEdge struct {
	b    byte
	next int32
}

func compareEdge(e trieEdge, b byte) int { return cmp.Compare(e.b, b) }

func (t *prefixTrie) insert(prefix string, id int32) {
	if len(t.nodes) == 0 {
		t.nodes = append(t.nodes, trieNode{})
	}
	n := int32(0)
	for i := 0; i < len(prefix); i++ {
		k, ok := slices.BinarySearchFunc(t.nodes[n].edges, prefix[i], compareEdge)
		if !ok {
			t.nodes = append(t.nodes, trieNode{})
			t.nodes[n].edges = slices.Insert(t.nodes[n].edges, k, trieEdge{b: prefix[i], next: int32(len(t.nodes) - 1)})
		}
		n = t.nodes[n].edges[k].next
	}
	if ids := t.nodes[n].routes; len(ids) == 0 || ids[len(ids)-1] != id {
		t.nodes[n].routes = append(ids, id)
	}
}

// longest 返回 s 开头最长的、有路由在此结束的前缀的长度和这些路由，没有时返回 0。
// 只走到前缀树里最长的前缀为止，不会扫描整条消息。
func (t *prefixTrie) longest(s string) (n int, ids []int32) {
	if len(t.nodes) == 0 {
		return 0, nil
	}
	node := int32(0)
	for i := 0; i < len(s); i++ {
		edges := t.nodes[node].edges
		k, ok := slices.BinarySearchFunc(edges, s[i], compareEdge)
		if !ok {
			break
		}
		node = edges[k].next
		if routes := t.nodes[node].routes; len(routes) > 0 {
			n, ids = i+1, routes
		}
	}
	return n, ids
}

// lookup 沿 text 走前缀树，把途经节点上结束的路由加入 dst。
func (t *prefixTrie) lookup(dst []int32, text string) []int32 {
	if len(t.nodes) == 0 {
		return dst
	}
	n := int32(0)
	for i := 0; i < len(text); i++ {
		edges := t.nodes[n].edges
		k, ok := slices.BinarySearchFunc(edges, text[i], compareEdge)
		if !ok {
			break
		}
		n = edges[k].next
		dst = addCandidates(dst, t.nodes[n].routes)
	}
	return dst
}
