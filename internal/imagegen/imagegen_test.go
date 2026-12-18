package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGenerateOpenAICompatible(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 0x22, G: 0x88, B: 0xcc, A: 0xff})
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, img); err != nil {
		t.Fatal(err)
	}
	var gotPath, gotAuth, gotModel, gotPrompt, gotSize string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		var req struct {
			Model  string `json:"model"`
			Prompt string `json:"prompt"`
			Size   string `json:"size"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		gotModel, gotPrompt, gotSize = req.Model, req.Prompt, req.Size
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"b64_json": base64.StdEncoding.EncodeToString(pngData.Bytes())}},
		})
	}))
	defer server.Close()

	result, err := Generate(context.Background(), Config{
		Provider: "openai",
		APIKey:   "test-key",
		BaseURL:  server.URL + "/v1",
		Model:    "test-image-model",
	}, "a small blue square", "512x512")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/images/generations" || gotAuth != "Bearer test-key" || gotModel != "test-image-model" ||
		gotPrompt != "a small blue square" || gotSize != "512x512" {
		t.Fatalf("request = %q/%q/%q/%q/%q", gotPath, gotAuth, gotModel, gotPrompt, gotSize)
	}
	if result.MimeType != "image/png" || !bytes.Equal(result.Data, pngData.Bytes()) {
		t.Fatalf("image result = %q / %d bytes", result.MimeType, len(result.Data))
	}
}

func TestGenerateRejectsMissingPrompt(t *testing.T) {
	if _, err := Generate(context.Background(), DefaultConfig(), "  ", ""); err == nil {
		t.Fatal("empty prompt should fail")
	}
}
