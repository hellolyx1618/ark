package store

import (
	"database/sql"
	"time"

	"github.com/hellolyx1618/ark/internal/timeutil"
)

// 库里可空的时间列是 INTEGER 毫秒时间戳：NULL 在 Go 里对应 time.Time 零值。

// nullMillis 把可空时间写成毫秒整数，零值写 NULL。
func nullMillis(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return timeutil.ToMillis(t)
}

// timeFromNullMillis 把可空毫秒整数读回 time.Time，NULL 读回零值。
func timeFromNullMillis(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return timeutil.FromMillis(v.Int64)
}

// nullMillisPtr 把可空时间指针写成毫秒整数，nil 写 NULL。
func nullMillisPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return timeutil.ToMillis(*t)
}

// timePtrFromNullMillis 把可空毫秒整数读回时间指针，NULL 读回 nil。
func timePtrFromNullMillis(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := timeutil.FromMillis(v.Int64)
	return &t
}
