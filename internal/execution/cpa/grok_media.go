package cpa

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"gpt-load/internal/outboundproxy"
	"gpt-load/internal/protocol"
	"gpt-load/internal/subscription/providers/grok"
	runtime "gpt-load/internal/subscription/runtime"
	"gpt-load/internal/videojobs"
)

type moderatedMedia struct{ mediaStatus }

func (moderatedMedia) ErrorCode() string { return "imagine:content-moderated" }

type grokPollError struct{ error }

func (e grokPollError) Unwrap() error { return e.error }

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
	edit := r.RequestPath == "/v1/images/edits"
	target, err := url.Parse(base)
	if err != nil {
		return providerResponse{}, err
	}
	cli := strings.EqualFold(target.Hostname(), "cli-chat-proxy.grok.com")
	if !video && !edit && r.RequestPath != "/v1/images/generations" {
		return providerResponse{}, mediaStatus(400)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(r.Payload, &fields) != nil || fields == nil || r.Model == "" {
		return providerResponse{}, mediaStatus(400)
	}
	for k, v := range fields {
		if string(v) == "null" {
			delete(fields, k)
		}
	}
	if audio := fields["generate_audio"]; video && audio != nil && string(audio) != "true" && string(audio) != "false" {
		return providerResponse{}, mediaStatus(400)
	}
	var prompt string
	if fields["prompt"] != nil && json.Unmarshal(fields["prompt"], &prompt) != nil {
		return providerResponse{}, mediaStatus(400)
	}
	if !video && r.Model == "grok-imagine" {
		r.Model = "grok-imagine-image-quality"
	}
	body := map[string]any{"model": r.Model}
	keys := []string{"aspect_ratio", "resolution"}
	if video {
		keys = append(keys, "duration", "generate_audio")
	} else {
		keys = append(keys, "n", "response_format", "quality")
	}
	for _, key := range keys {
		if v, ok := fields[key]; ok {
			body[key] = v
		}
	}
	if err := grokMediaInputs(body, fields, edit, video, cli); err != nil {
		return providerResponse{}, err
	}
	if strings.TrimSpace(prompt) != "" {
		body["prompt"] = prompt
	} else if !video || (body["image"] == nil && body["reference_images"] == nil) {
		return providerResponse{}, mediaStatus(400)
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return providerResponse{}, err
	}
	call := func(ctx context.Context, method, path string, data []byte) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+c.AccessToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		if cli {
			req.Header.Set("X-XAI-Token-Auth", "xai-grok-cli")
			req.Header.Set("x-userid", c.AccountID)
			req.Header.Set("x-grok-client-version", grok.MediaClientVersion)
			req.Header.Set("x-grok-client-identifier", "grok-shell")
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			if resp.StatusCode == http.StatusBadRequest {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16384))
				if bytes.Contains(raw, []byte("imagine:content-moderated")) {
					return nil, moderatedMedia{mediaStatus(resp.StatusCode)}
				}
			}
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
	raw, err := call(ctx, http.MethodPost, strings.TrimPrefix(r.RequestPath, "/v1"), payload)
	if err != nil {
		return providerResponse{}, err
	}
	if video {
		var job struct {
			RequestID string `json:"request_id"`
			ID        string
			TaskID    string `json:"task_id"`
			Data      struct {
				RequestID string `json:"request_id"`
				ID        string
			}
		}
		if json.Unmarshal(raw, &job) != nil {
			return providerResponse{}, mediaStatus(502)
		}
		id := ""
		for _, v := range []string{job.RequestID, job.ID, job.TaskID, job.Data.RequestID, job.Data.ID} {
			if v != "" {
				id = v
				break
			}
		}
		if !videoID.MatchString(id) {
			return providerResponse{}, mediaStatus(502)
		}
		poll := func(ctx context.Context) ([]byte, error) {
			defer client.CloseIdleConnections()
			for {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(interval):
				}
				if !videojobs.Active(ctx) {
					return nil, context.Canceled
				}
				data, err := call(ctx, http.MethodGet, "/videos/"+id, nil)
				if err != nil {
					return nil, err
				}
				var result struct {
					Status string
					Video  struct{ URL string }
				}
				if json.Unmarshal(data, &result) != nil {
					return nil, mediaStatus(502)
				}
				switch result.Status {
				case "pending", "processing", "queued":
					continue
				case "done":
					if strings.HasPrefix(result.Video.URL, "https://") {
						return data, nil
					}
				}
				return nil, mediaStatus(502)
			}
		}
		if t := videojobs.From(ctx); t != nil {
			raw, _ = json.Marshal(map[string]string{"request_id": t.Start(ctx, poll)})
		} else {
			raw, err = poll(ctx)
			if err != nil {
				return providerResponse{}, grokPollError{err}
			}
		}
	} else {
		var result struct{ Data []json.RawMessage }
		if json.Unmarshal(raw, &result) != nil || len(result.Data) == 0 {
			return providerResponse{}, mediaStatus(502)
		}
	}
	return providerResponse{StatusCode: 200, Payload: raw, Headers: http.Header{"Content-Type": {"application/json"}}, UpstreamProtocol: protocol.OpenAIImages}, nil
}
