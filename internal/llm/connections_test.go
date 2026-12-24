package llm

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

type connectionStore map[string]string

func (s connectionStore) GetSetting(_ context.Context, key string) (string, error) {
	return s[key], nil
}

func (s connectionStore) SetSetting(_ context.Context, key, value string) error {
	s[key] = value
	return nil
}

func TestLoadConnectionsFallsBackToLegacySettings(t *testing.T) {
	store := connectionStore{
		SettingProvider: string(OpenAI),
		SettingModel:    "gpt-test",
		SettingBaseURL:  "https://gateway.example/v1",
		SettingAPIKey:   "sk-legacy",
	}
	conns, active, stored, err := LoadConnections(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if stored {
		t.Error("只有旧版设置时不应报告已保存连接列表")
	}
	if len(conns) != 1 || active != DefaultConnectionID {
		t.Fatalf("迁移后的连接 = %+v，当前 = %q", conns, active)
	}
	want := Connection{
		ID:       DefaultConnectionID,
		Provider: OpenAI,
		Model:    "gpt-test",
		BaseURL:  "https://gateway.example/v1",
		APIKey:   "sk-legacy",
	}
	if !reflect.DeepEqual(conns[0], want) {
		t.Errorf("迁移后的连接 = %+v，期望 %+v", conns[0], want)
	}
}

func TestLegacyConnectionUsesProviderDefaults(t *testing.T) {
	store := connectionStore{SettingProvider: string(Ollama)}
	conns, _, _, err := LoadConnections(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if len(conns) != 1 {
		t.Fatalf("应合成一条连接，实际 %+v", conns)
	}
	if conns[0].Provider != Ollama || conns[0].Model != "" || conns[0].BaseURL != "http://localhost:11434/v1" {
		t.Errorf("Ollama 旧设置应回退到自己的默认值：%+v", conns[0])
	}
}

func TestLegacyConnectionWithoutSettingsUsesDeepSeek(t *testing.T) {
	conns, active, stored, err := LoadConnections(context.Background(), connectionStore{})
	if err != nil {
		t.Fatal(err)
	}
	if stored || active != DefaultConnectionID || len(conns) != 1 {
		t.Fatalf("没有设置时应得到默认连接：%+v / %q / %v", conns, active, stored)
	}
	if conns[0].Provider != DeepSeek || conns[0].Model != "deepseek-flash" {
		t.Errorf("默认连接 = %+v", conns[0])
	}
}

func TestSaveConnectionsRoundTrip(t *testing.T) {
	ctx := context.Background()
	store := connectionStore{}
	list := []Connection{
		{
			ID: "a", Name: "DeepSeek", Provider: DeepSeek,
			Model: "deepseek-flash", BaseURL: "https://api.deepseek.com", APIKey: "sk-a",
		},
		{
			ID: "b", Name: "方舟", Provider: OpenAI,
			Model: "deepseek-v4-1-flash", BaseURL: "https://ark.example/api/v3", APIKey: "sk-b",
		},
	}
	if err := SaveConnections(ctx, store, list, "b"); err != nil {
		t.Fatal(err)
	}
	got, active, stored, err := LoadConnections(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if !stored || active != "b" {
		t.Fatalf("stored=%v active=%q", stored, active)
	}
	if !reflect.DeepEqual(got, list) {
		t.Errorf("读回的连接 = %+v，期望 %+v", got, list)
	}
}

func TestSaveActiveSettingsMirrorsLegacyKeys(t *testing.T) {
	ctx := context.Background()
	store := connectionStore{}
	conn := Connection{
		ID: "a", Provider: OpenAI, Model: "model-x",
		BaseURL: "https://gateway.example/v1", APIKey: "sk-x",
	}
	if err := SaveActiveSettings(ctx, store, conn); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		SettingProvider: "openai",
		SettingModel:    "model-x",
		SettingBaseURL:  "https://gateway.example/v1",
		SettingAPIKey:   "sk-x",
	}
	for key, value := range want {
		if got := store[key]; got != value {
			t.Errorf("%s = %q，期望 %q", key, got, value)
		}
	}
}

func TestLoadConnectionsNormalizesMissingIDs(t *testing.T) {
	ctx := context.Background()
	store := connectionStore{}
	list := []Connection{
		{Provider: "", Model: " m "},
		{ID: "dup", Provider: DeepSeek, Model: "a"},
		{ID: "dup", Provider: OpenAI, Model: " b "},
	}
	data, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	store[SettingConnections] = string(data)
	store[SettingActiveConnection] = "dup"
	got, _, stored, err := LoadConnections(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if !stored || len(got) != 3 {
		t.Fatalf("stored=%v 连接 = %+v", stored, got)
	}
	if got[0].ID == "" || got[0].Provider != DeepSeek || got[0].Model != "m" {
		t.Errorf("缺失 ID 与供应商应被补齐并去空白：%+v", got[0])
	}
	if got[1].ID != "dup" || got[2].ID == "" || got[2].ID == "dup" {
		t.Errorf("重复 ID 应重新分配：%q / %q", got[1].ID, got[2].ID)
	}
	if got[2].Model != "b" {
		t.Errorf("模型名应去除首尾空白：%q", got[2].Model)
	}
}
