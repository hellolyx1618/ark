package store

import (
	"context"
	"testing"
	"time"

	"github.com/hellolyx1618/ark/internal/domain"
)

// TestSchemaTimeColumnsAreIntegerMillis 锁定时间存储约定：库里所有时间列都是
// INTEGER（UTC 毫秒时间戳），不再有带/不带时区的 TIMESTAMP 文本。
func TestSchemaTimeColumnsAreIntegerMillis(t *testing.T) {
	st, err := InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	rows, err := st.db.Query(`SELECT m.name, p.name, p.type
		FROM sqlite_master m JOIN pragma_table_info(m.name) p
		WHERE m.type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	timeColumns := map[string]bool{
		"created_at": true, "updated_at": true, "create_time": true, "update_time": true,
		"started_at": true, "finished_at": true, "ts_start": true, "timestamp": true,
	}
	seen := map[string]bool{}
	for rows.Next() {
		var table, column, columnType string
		if err := rows.Scan(&table, &column, &columnType); err != nil {
			t.Fatal(err)
		}
		if !timeColumns[column] {
			continue
		}
		seen[column] = true
		if columnType != "INTEGER" {
			t.Errorf("%s.%s 应为 INTEGER 毫秒时间戳，实际声明为 %q", table, column, columnType)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for name := range timeColumns {
		if !seen[name] {
			t.Errorf("schema 中没有找到时间列 %s", name)
		}
	}
}

// TestSchemaTimeDefaultIsMillis 默认值也必须是毫秒整数：不能退回
// CURRENT_TIMESTAMP 的 UTC 文本。
func TestSchemaTimeDefaultIsMillis(t *testing.T) {
	st, err := InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	before := time.Now().UnixMilli()
	if _, err := st.db.Exec(`INSERT INTO source_videos(origin_path) VALUES ('/v.mp4')`); err != nil {
		t.Fatal(err)
	}
	after := time.Now().UnixMilli()

	var created int64
	if err := st.db.QueryRow(`SELECT created_at FROM source_videos`).Scan(&created); err != nil {
		t.Fatal(err)
	}
	if created < before || created > after {
		t.Fatalf("默认 created_at 应为当前 UTC 毫秒时间戳（%d..%d），实际 %d", before, after, created)
	}
}

// TestPhotoTsStartRoundTripsAsUTCMillis 带时区的拍摄时间写入后应存成同一时刻的
// UTC 毫秒整数，回读仍等于原时刻，且不依赖写入方所在的时区。
func TestPhotoTsStartRoundTripsAsUTCMillis(t *testing.T) {
	st, err := InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	zone := time.FixedZone("UTC+8", 8*3600)
	when := time.Date(2024, 3, 5, 18, 30, 0, 123000000, zone)
	vector := make([]float32, domain.EmbeddingDim)
	vector[0] = 1
	id, err := st.Photos.AddPhoto(ctx, domain.Photo{OriginPath: "/photos/time.jpg", TsStart: &when}, vector)
	if err != nil {
		t.Fatal(err)
	}

	var tsType string
	var stored int64
	if err := st.db.QueryRow(`SELECT typeof(ts_start), ts_start FROM source_photos WHERE id=?`, id).Scan(&tsType, &stored); err != nil {
		t.Fatal(err)
	}
	if tsType != "integer" || stored != when.UnixMilli() {
		t.Fatalf("ts_start 应存为整数 %d，实际 %q %d", when.UnixMilli(), tsType, stored)
	}

	got, err := st.Photos.QueryPhotoTimeline(ctx, when.Add(-time.Hour), when.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].TsStart == nil || !got[0].TsStart.Equal(when) {
		t.Fatalf("回读的拍摄时间应为 %v，实际 %+v", when, got)
	}
	if got[0].TsStart.Location() != time.UTC {
		t.Errorf("回读时间应位于 UTC，实际 %v", got[0].TsStart.Location())
	}
}
