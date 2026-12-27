package cpa

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"gpt-load/internal/outboundproxy"
	"gpt-load/internal/protocol"
	"gpt-load/internal/subscription/providers/grok"
	runtime "gpt-load/internal/subscription/runtime"
)

type mediaStatus int

func (s mediaStatus) StatusCode() int { return int(s) }
func (s mediaStatus) Error() string   { return http.StatusText(int(s)) }

var videoID = regexp.MustCompile("^[A-Za-z0-9_-]{1,256}$")

func executeGrokMedia(ctx context.Context, c grok.Credential, r providerRequest) (providerResponse, error) {
	proxy := outboundproxy.Effective{}
	if r.ProxyURL != "" {
		proxy = outboundproxy.Effective{Source: outboundproxy.SourceGroup, Config: outboundproxy.Config{Mode: outboundproxy.ModeCustom, URL: r.ProxyURL}}
	} else if r.ProxyFromEnvironment {
		proxy.Config.Mode = outboundproxy.ModeEnvironment
	}
	client, err := runtime.HTTPClient(runtime.WithNetworkContext(ctx, runtime.NetworkContext{Proxy: proxy}))
	if err != nil {
		return providerResponse{}, err
	}
	defer client.CloseIdleConnections()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	base, err := grok.MediaBase(r.BaseURL)
	if err != nil {
		return providerResponse{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	return runGrokMedia(ctx, client, base, c, r, 3*time.Second)
}

// Keep submission and polling on one credential and one target. Never replay a POST here.
func runGrokMedia(ctx context.Context, client *http.Client, base string, c grok.Credential, r providerRequest, interval time.Duration) (providerResponse, error) {
	video := r.RequestPath == "/v1/videos/generations"
	if !video && r.RequestPath != "/v1/images/generations" {
		return providerResponse{}, mediaStatus(400)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(r.Payload, &fields) != nil || fields == nil || r.Model == "" {
		return providerResponse{}, mediaStatus(400)
	}
	var prompt string
	if json.Unmarshal(fields["prompt"], &prompt) != nil || strings.TrimSpace(prompt) == "" {
		return providerResponse{}, mediaStatus(400)
	}
	if !video && r.Model == "grok-imagine" {
		r.Model = "grok-imagine-image-quality"
	}
	if video && r.Model == "grok-imagine-video-1.5-preview" {
		r.Model = "grok-imagine-video-1.5"
	}
	body := map[string]any{"model": r.Model, "prompt": prompt}
	keys := []string{"aspect_ratio", "resolution"}
	if video {
		keys = append(keys, "duration")
	} else {
		keys = append(keys, "n", "response_format", "quality")
	}
	for _, key := range keys {
		if v, ok := fields[key]; ok {
			body[key] = v
		}
	}
	if fields["image"] != nil || fields["images"] != nil {
		return providerResponse{}, mediaStatus(400)
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return providerResponse{}, err
	}
	call := func(method, path string, data []byte) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+c.AccessToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-XAI-Token-Auth", "xai-grok-cli")
		req.Header.Set("x-userid", c.AccountID)
		req.Header.Set("x-grok-client-version", grok.MediaClientVersion)
		req.Header.Set("x-grok-client-identifier", "grok-shell")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, mediaStatus(resp.StatusCode)
		}
		const limit = 32 << 20
		raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil {
			return nil, err
		}
		if len(raw) > limit || !json.Valid(raw) {
			return nil, mediaStatus(502)
		}
		return raw, nil
	}
	raw, err := call(http.MethodPost, strings.TrimPrefix(r.RequestPath, "/v1"), payload)
	if err != nil {
		return providerResponse{}, err
	}
	if video {
		var job struct {
			ID string `json:"request_id"`
		}
		if json.Unmarshal(raw, &job) != nil || !videoID.MatchString(job.ID) {
			return providerResponse{}, mediaStatus(502)
		}
		for {
			select {
			case <-ctx.Done():
				return providerResponse{}, ctx.Err()
			case <-time.After(interval):
			}
			raw, err = call(http.MethodGet, "/videos/"+job.ID, nil)
			if err != nil {
				return providerResponse{}, err
			}
			var result struct {
				Status string
				Video  struct{ URL string }
			}
			if json.Unmarshal(raw, &result) != nil {
				return providerResponse{}, mediaStatus(502)
			}
			if result.Status == "pending" || result.Status == "processing" || result.Status == "queued" {
				continue
			}
			if result.Status != "done" || !strings.HasPrefix(result.Video.URL, "https://") {
				return providerResponse{}, mediaStatus(502)
			}
			break
		}
	} else {
		var result struct{ Data []json.RawMessage }
		if json.Unmarshal(raw, &result) != nil || len(result.Data) == 0 {
			return providerResponse{}, mediaStatus(502)
		}
	}
	return providerResponse{StatusCode: 200, Payload: raw, Headers: http.Header{"Content-Type": {"application/json"}}, UpstreamProtocol: protocol.OpenAIImages}, nil
}
