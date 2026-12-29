package llm

import (
	"context"
	"reflect"
	"testing"
)

// connStore 是 ConnectionStore 的内存实现，供 llm 包单元测试使用。
type connStore struct {
	list   []Connection
	active string
}

func (s *connStore) ListConnections(_ context.Context) ([]Connection, error) {
	return append([]Connection(nil), s.list...), nil
}

func (s *connStore) GetConnection(_ context.Context, id string) (Connection, bool, error) {
	for _, conn := range s.list {
		if conn.ID == id {
			return conn, true, nil
		}
	}
	return Connection{}, false, nil
}

func (s *connStore) SaveConnection(_ context.Context, conn Connection) error {
	for i := range s.list {
		if s.list[i].ID == conn.ID {
			s.list[i] = conn
			return nil
		}
	}
	s.list = append(s.list, conn)
	return nil
}

func (s *connStore) DeleteConnection(_ context.Context, id string) error {
	for i := range s.list {
		if s.list[i].ID == id {
			s.list = append(s.list[:i], s.list[i+1:]...)
			return nil
		}
	}
	return nil
}

func (s *connStore) ActiveConnectionID(_ context.Context) (string, error) {
	return s.active, nil
}

func (s *connStore) SetActiveConnectionID(_ context.Context, id string) error {
	s.active = id
	return nil
}

func (s *connStore) DeleteAndActivateConnection(ctx context.Context, deleteID, activeID string) error {
	if err := s.DeleteConnection(ctx, deleteID); err != nil {
		return err
	}
	return s.SetActiveConnectionID(ctx, activeID)
}

func TestLoadConnectionsWithoutStoredRowsUsesDefault(t *testing.T) {
	conns, active, stored, err := LoadConnections(context.Background(), &connStore{})
	if err != nil {
		t.Fatal(err)
	}
	if stored || active != DefaultConnectionID || len(conns) != 1 {
		t.Fatalf("没有保存过连接时应得到默认连接：%+v / %q / %v", conns, active, stored)
	}
	if conns[0].Provider != DeepSeek || conns[0].Model != "deepseek-flash" {
		t.Errorf("默认连接 = %+v", conns[0])
	}
}

func TestSaveConnectionRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := &connStore{}
	list := []Connection{
		{
			ID: "a", Name: "DeepSeek", Provider: DeepSeek,
			Model: "deepseek-flash", BaseURL: "https://api.deepseek.com", APIKey: "sk-a",
			ContextWindow: 65536,
		},
		{
			ID: "b", Name: "方舟", Provider: OpenAI,
			Model: "deepseek-v4-1-flash", BaseURL: "https://ark.example/api/v3", APIKey: "sk-b",
		},
	}
	for _, conn := range list {
		if err := SaveConnection(ctx, s, conn); err != nil {
			t.Fatal(err)
		}
	}
	if err := SetActiveConnection(ctx, s, "b"); err != nil {
		t.Fatal(err)
	}
	got, active, stored, err := LoadConnections(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if !stored || active != "b" {
		t.Fatalf("stored=%v active=%q", stored, active)
	}
	if !reflect.DeepEqual(got, list) {
		t.Errorf("读回的连接 = %+v，期望 %+v", got, list)
	}
	activeConn, err := ActiveConnection(ctx, s)
	if err != nil || activeConn.ID != "b" {
		t.Errorf("当前连接 = %+v / %v", activeConn, err)
	}
}

func TestLoadConnectionsCanonicalizesSingleRow(t *testing.T) {
	ctx := context.Background()
	s := &connStore{
		list: []Connection{
			{ID: "a", Provider: DeepSeek, Model: "deepseek-v4-flash", APIKey: "sk-a"},
			{ID: "b", Provider: OpenAI, Model: "custom-model", APIKey: "sk-b"},
		},
		active: "a",
	}
	got, active, stored, err := LoadConnections(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if !stored || active != "a" {
		t.Fatalf("stored=%v active=%q", stored, active)
	}
	if got[0].Model != "deepseek-flash" || s.list[0].Model != "deepseek-flash" {
		t.Errorf("旧默认模型应升级并写回：%q / %q", got[0].Model, s.list[0].Model)
	}
	if got[1].Model != "custom-model" || s.list[1].Model != "custom-model" {
		t.Errorf("自定义模型名不应改写：%q", got[1].Model)
	}
}

func TestDeleteConnection(t *testing.T) {
	ctx := context.Background()
	s := &connStore{
		list: []Connection{
			{ID: "a", Provider: DeepSeek, Model: "deepseek-flash"},
			{ID: "b", Provider: OpenAI, Model: "gpt-test"},
		},
		active: "b",
	}
	if err := DeleteConnection(ctx, s, "b", "a"); err != nil {
		t.Fatal(err)
	}
	got, active, stored, err := LoadConnections(ctx, s)
	if err != nil || !stored || active != "a" || len(got) != 1 || got[0].ID != "a" {
		t.Fatalf("删除并切换后 = %+v / %q / %v / %v", got, active, stored, err)
	}
}

func TestSaveConnectionNormalizesMissingID(t *testing.T) {
	ctx := context.Background()
	s := &connStore{}
	if err := SaveConnection(ctx, s, Connection{Provider: "", Model: " m "}); err != nil {
		t.Fatal(err)
	}
	if err := SaveConnection(ctx, s, Connection{Provider: OpenAI, Model: "b"}); err != nil {
		t.Fatal(err)
	}
	got, _, _, err := LoadConnections(ctx, s)
	if err != nil || len(got) != 2 {
		t.Fatalf("连接 = %+v / %v", got, err)
	}
	if got[0].ID != "conn-1" || got[0].Provider != DeepSeek || got[0].Model != "m" {
		t.Errorf("缺失 ID 与供应商应被补齐并去空白：%+v", got[0])
	}
	if got[1].ID != "conn-2" || got[1].Model != "b" {
		t.Errorf("自动分配 ID 应避开已用值：%+v", got[1])
	}
}
