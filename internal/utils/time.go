// 时间存储口径：数据库时间列统一存 UTC 毫秒时间戳（SQLite INTEGER）。
package utils

import "time"

// NowMillis 返回当前 UTC 时刻的毫秒时间戳。
func NowMillis() int64 { return time.Now().UnixMilli() }

// ToMillis 把 time.Time 转成写库用的 UTC 毫秒时间戳。
func ToMillis(t time.Time) int64 { return t.UnixMilli() }

// FromMillis 把库里的 UTC 毫秒时间戳读回 time.Time（UTC 时区）。
func FromMillis(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

// Truncate 把时间截断到毫秒并转成 UTC。库里的精度是毫秒，内存里也保持一致，
// 写前写后、读前读后才能相等。
func Truncate(t time.Time) time.Time { return t.UTC().Truncate(time.Millisecond) }

// Now 返回截断到毫秒的当前 UTC 时间。
func Now() time.Time { return FromMillis(NowMillis()) }
