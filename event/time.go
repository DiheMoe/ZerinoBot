package event

import (
	"math"
	"time"
)

// Time 是事件中的时间戳，支持 RFC 3339 字符串及 Unix 秒（数字或数字串），解码为 UTC。
// 格式无法识别或年份超出 [0, 9999] 时解码为零值而不报错。
type Time struct{ time.Time }

// UnmarshalJSON 按 [Time] 的规则解码 b。
func (t *Time) UnmarshalJSON(b []byte) error {
	t.Time = parseTime(b)
	return nil
}

func parseTime(b []byte) time.Time {
	if len(b) >= 2 && b[0] == '"' && b[len(b)-1] == '"' {
		if sec, ok := unixSeconds(b[1:len(b)-1], false); ok {
			return inUTC(time.Unix(sec, 0))
		}
		var t time.Time
		if t.UnmarshalJSON(b) != nil {
			return time.Time{}
		}
		return inUTC(t)
	}
	if sec, ok := unixSeconds(b, true); ok {
		return inUTC(time.Unix(sec, 0))
	}
	return time.Time{}
}

func unixSeconds(b []byte, signed bool) (int64, bool) {
	neg := signed && len(b) > 0 && b[0] == '-'
	if neg {
		b = b[1:]
	}
	if len(b) == 0 {
		return 0, false
	}
	var n int64
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		d := int64(c - '0')
		if n > (math.MaxInt64-d)/10 {
			return 0, false
		}
		n = n*10 + d
	}
	if neg {
		n = -n
	}
	return n, true
}

// 超出 [0, 9999] 年份的 time.Time 无法再编码为 JSON，归零处理。
func inUTC(t time.Time) time.Time {
	t = t.UTC()
	if y := t.Year(); y < 0 || y > 9999 {
		return time.Time{}
	}
	return t
}
