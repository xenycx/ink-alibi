package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func pngBytes() []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	return b.Bytes()
}

func TestGenerate(t *testing.T) {
	img := pngBytes()
	var gotAuth, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		switch {
		case strings.Contains(r.URL.Path, "flux"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]string{"image": base64.StdEncoding.EncodeToString(img)}})
		case strings.Contains(r.URL.Path, "dreamshaper"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"message":"bad input"}]}`))
		default:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(img)
		}
	}))
	defer srv.Close()
	old := BaseURL
	BaseURL = srv.URL + "/accounts/"
	defer func() { BaseURL = old }()

	c := &Client{HTTP: srv.Client(), Creds: func() Creds { return Creds{AccountID: "acc", Token: "tok"} }}
	b, mime, err := c.Generate(context.Background(), Models[0].ID, "a crown")
	if err != nil || mime != "image/png" || !bytes.Equal(b, img) {
		t.Fatalf("flux: %v %s", err, mime)
	}
	if gotAuth != "Bearer tok" || gotPath != "/accounts/acc/ai/run/@cf/black-forest-labs/flux-1-schnell" || gotBody["prompt"] != "a crown" {
		t.Fatalf("request: %q %q %v", gotAuth, gotPath, gotBody)
	}
	if _, _, err := c.Generate(context.Background(), "@cf/bytedance/stable-diffusion-xl-lightning", "a crown"); err != nil {
		t.Fatalf("binary model: %v", err)
	}
	if gotBody["width"] == nil {
		t.Fatal("sdxl gets width/height")
	}
	if _, _, err := c.Generate(context.Background(), "@cf/lykon/dreamshaper-8-lcm", "a crown"); err == nil || !strings.Contains(err.Error(), "bad input") {
		t.Fatalf("api error: %v", err)
	}
	if _, _, err := c.Generate(context.Background(), "nope", "a crown"); err != ErrBadModel {
		t.Fatal(err)
	}
	if _, _, err := c.Generate(context.Background(), Models[0].ID, "x"); err != ErrBadPrompt {
		t.Fatal(err)
	}
	empty := &Client{Creds: func() Creds { return Creds{} }}
	if _, _, err := empty.Generate(context.Background(), Models[0].ID, "a crown"); err != ErrUnavailable {
		t.Fatal(err)
	}
}
