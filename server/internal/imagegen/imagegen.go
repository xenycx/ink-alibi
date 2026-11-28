// Package imagegen calls Cloudflare Workers AI text-to-image models to make
// artwork for admin-created shop items. Credentials come from the environment
// (CF_ACCOUNT_ID / CF_API_TOKEN, or the CLOUDFLARE_* spellings) or from the
// admin console; the environment wins.
package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Model is one Workers AI text-to-image model.
type Model struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Note string `json:"note"`
	// flux: input {prompt, steps}, output JSON {result:{image:<base64>}};
	// otherwise input {prompt, width, height, num_steps}, output PNG bytes.
	flux bool
}

// Models are the selectable models, the default first.
var Models = []Model{
	{ID: "@cf/black-forest-labs/flux-1-schnell", Name: "FLUX.1 schnell", Note: "Fast, best prompt following", flux: true},
	{ID: "@cf/bytedance/stable-diffusion-xl-lightning", Name: "SDXL Lightning", Note: "Fast, 1024 px"},
	{ID: "@cf/lykon/dreamshaper-8-lcm", Name: "DreamShaper 8 LCM", Note: "Illustrated, soft"},
	{ID: "@cf/stabilityai/stable-diffusion-xl-base-1.0", Name: "SDXL base 1.0", Note: "Slower, detailed"},
}

// ModelByID returns the model or nil.
func ModelByID(id string) *Model {
	for i := range Models {
		if Models[i].ID == id {
			return &Models[i]
		}
	}
	return nil
}

// Creds are a Cloudflare account id and an API token with Workers AI access.
type Creds struct {
	AccountID string
	Token     string
}

// Ready reports whether both values are set.
func (c Creds) Ready() bool { return c.AccountID != "" && c.Token != "" }

// EnvCreds returns the credentials from the environment (zero when unset).
func EnvCreds() Creds {
	get := func(a, b string) string {
		if v := strings.TrimSpace(os.Getenv(a)); v != "" {
			return v
		}
		return strings.TrimSpace(os.Getenv(b))
	}
	c := Creds{AccountID: get("CF_ACCOUNT_ID", "CLOUDFLARE_ACCOUNT_ID"), Token: get("CF_API_TOKEN", "CLOUDFLARE_API_TOKEN")}
	if !c.Ready() {
		return Creds{}
	}
	return c
}

// Errors.
var (
	ErrUnavailable = errors.New("imagegen: no Cloudflare credentials")
	ErrBadModel    = errors.New("imagegen: unknown model")
	ErrBadPrompt   = errors.New("imagegen: prompt must be 3..600 characters")
	ErrBadImage    = errors.New("imagegen: the model returned no usable image")
)

// MaxBytes caps one generated image.
const MaxBytes = 8 << 20

// BaseURL can be overridden in tests.
var BaseURL = "https://api.cloudflare.com/client/v4/accounts/"

// Client generates images. Creds is read on every call (runtime changes apply).
type Client struct {
	HTTP  *http.Client
	Creds func() Creds
}

// Ready reports whether credentials are configured.
func (c *Client) Ready() bool { return c != nil && c.Creds != nil && c.Creds().Ready() }

// Generate runs model on prompt and returns the image bytes and MIME type
// (image/png, image/jpeg or image/webp).
func (c *Client) Generate(ctx context.Context, modelID, prompt string) ([]byte, string, error) {
	if !c.Ready() {
		return nil, "", ErrUnavailable
	}
	m := ModelByID(modelID)
	if m == nil {
		return nil, "", ErrBadModel
	}
	prompt = strings.TrimSpace(prompt)
	if n := len([]rune(prompt)); n < 3 || n > 600 {
		return nil, "", ErrBadPrompt
	}
	var in any
	if m.flux {
		in = map[string]any{"prompt": prompt, "steps": 6}
	} else {
		in = map[string]any{"prompt": prompt, "width": 768, "height": 768, "num_steps": 8,
			"negative_prompt": "text, letters, watermark, signature, blurry, low quality"}
	}
	body, _ := json.Marshal(in)
	cr := c.Creds()
	url := BaseURL + cr.AccountID + "/ai/run/" + m.ID
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+cr.Token)
	req.Header.Set("Content-Type", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("imagegen: request: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxBytes*2))
	if err != nil {
		return nil, "", fmt.Errorf("imagegen: read: %w", err)
	}
	isJSON := strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json")
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("imagegen: %s", apiError(resp.StatusCode, raw))
	}
	img := raw
	if isJSON {
		var out struct {
			Success bool `json:"success"`
			Result  struct {
				Image string `json:"image"`
			} `json:"result"`
		}
		if json.Unmarshal(raw, &out) != nil || out.Result.Image == "" {
			return nil, "", fmt.Errorf("imagegen: %s", apiError(resp.StatusCode, raw))
		}
		img, err = base64.StdEncoding.DecodeString(out.Result.Image)
		if err != nil {
			return nil, "", ErrBadImage
		}
	}
	mime := Sniff(img)
	if mime == "" || len(img) > MaxBytes {
		return nil, "", ErrBadImage
	}
	return img, mime, nil
}

// Sniff returns the image MIME type of b, or "" when it is not PNG/JPEG/WebP.
func Sniff(b []byte) string {
	switch t := http.DetectContentType(b); t {
	case "image/png", "image/jpeg", "image/webp":
		return t
	}
	return ""
}

// apiError extracts Cloudflare's error message (never the token).
func apiError(status int, raw []byte) string {
	var e struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(raw, &e) == nil && len(e.Errors) > 0 && e.Errors[0].Message != "" {
		msg := e.Errors[0].Message
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return fmt.Sprintf("status %d: %s", status, msg)
	}
	return fmt.Sprintf("status %d", status)
}
