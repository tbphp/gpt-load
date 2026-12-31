package cpa

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gpt-load/internal/execution"
	"gpt-load/internal/subscription/providers/grok"
	"gpt-load/internal/videojobs"
)

func TestGrokMediaGeneration(t *testing.T) {
	var polls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic" || r.Header.Get("x-userid") != "" || r.Header.Get("X-XAI-Token-Auth") != "" {
			t.Error("missing original account")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/images/generations":
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["model"] != "grok-imagine-image" || body["prompt"] != "cat" || body["user"] != nil {
				t.Error("unexpected image request")
			}
			fmt.Fprint(w, `{"data":[{"url":"https://example.org/image"}]}`)
		case "POST /v1/videos/generations":
			fmt.Fprint(w, `{"request_id":"job-1"}`)
		case "GET /v1/videos/job-1":
			if polls.Add(1) == 1 {
				fmt.Fprint(w, `{"status":"pending"}`)
				return
			}
			fmt.Fprint(w, `{"status":"done","video":{"url":"https://example.org/video"}}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	for _, kind := range []string{"image", "video"} {
		r := providerRequest{Model: "grok-imagine-" + kind, RequestPath: "/v1/" + kind + "s/generations", Payload: []byte(`{"prompt":"cat","user":"ignored"}`)}
		resp, err := runGrokMedia(t.Context(), s.Client(), s.URL+"/v1", grok.Credential{AccessToken: "synthetic", AccountID: "example"}, r, 0)
		if err != nil || resp.StatusCode != 200 || !json.Valid(resp.Payload) {
			t.Fatalf("%s: %v", kind, err)
		}
	}
	if polls.Load() != 2 {
		t.Fatal("expected two polls")
	}
}
func TestGrokMediaRejectsUnsafeJobID(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Error("unexpected poll")
		}
		fmt.Fprint(w, `{"request_id":"../other"}`)
	}))
	defer s.Close()
	_, err := runGrokMedia(t.Context(), s.Client(), s.URL, grok.Credential{}, providerRequest{Model: "grok-imagine-video", RequestPath: "/v1/videos/generations", Payload: []byte(`{"prompt":"cat"}`)}, 0)
	if err != mediaStatus(502) {
		t.Fatalf("got %v", err)
	}
}

func TestGrokMediaAsyncVideoWithImage(t *testing.T) {
	var store videojobs.Store
	ctx, ticket := store.Reserve(t.Context(), 1)
	defer ticket.Release()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("wrong account")
		}
		if r.Method == "POST" {
			var body struct {
				Image         struct{ URL string }
				Model         string
				GenerateAudio *bool `json:"generate_audio"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Image.URL != "https://example.org/source" || body.GenerateAudio == nil || *body.GenerateAudio || body.Model != "grok-imagine-video-1.5" {
				t.Error("wrong image or model")
			}
			fmt.Fprint(w, `{"data":{"request_id":"remote-1"}}`)
			return
		}
		if r.URL.Path != "/v1/videos/remote-1" {
			t.Error("wrong upstream job")
		}
		fmt.Fprint(w, `{"status":"done","video":{"url":"https://example.org/clip"}}`)
	}))
	defer s.Close()
	resp, err := runGrokMedia(ctx, s.Client(), s.URL+"/v1", grok.Credential{AccessToken: "synthetic"}, providerRequest{RequestPath: "/v1/videos/generations", Model: "grok-imagine-video-1.5", Payload: []byte(`{"generate_audio":false,"image":{"image_url":{"url":"https://example.org/source"}},"prompt":null,"images":null}`)}, 0)
	var id struct {
		ID string `json:"request_id"`
	}
	if err != nil || json.Unmarshal(resp.Payload, &id) != nil || id.ID == "" || id.ID == "remote-1" {
		t.Fatalf("invalid job response: %v", err)
	}
	ticket.Release()
	if _, ok := store.Lookup(2, id.ID); ok {
		t.Fatal("other key read job")
	}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		raw, ok := store.Lookup(1, id.ID)
		if ok && strings.Contains(string(raw), "https://example.org/clip") {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no async result")
}

func TestGrokImageRefs(t *testing.T) {
	for _, tt := range []struct {
		input     string
		edit, cli bool
		want      string
	}{
		{`{"images":["https://example.org/a"]}`, true, false, `{"images":[{"type":"image_url","url":"https://example.org/a"}]}`},
		{`{"image":"https://example.org/a"}`, false, true, `{"image":{"image_url":"https://example.org/a"}}`},
		{`{"reference_images":["https://example.org/a"]}`, false, false, `{"reference_images":[{"url":"https://example.org/a"}]}`},
		{`{"images":[{"url":"https://example.org/a"}]}`, false, false, `{"image":{"url":"https://example.org/a"}}`},
		{`{"image":"https://example.org/a","reference_images":["https://example.org/b"]}`, false, false, `{"image":{"url":"https://example.org/a"},"reference_images":[{"url":"https://example.org/b"}]}`},
		{`{"image":{}}`, false, false, ""},
		{`{"images":[]}`, true, false, ""},
		{`{"image":"https://example.org/a","reference_images":[]}`, false, false, ""},
	} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(tt.input), &fields); err != nil {
			t.Fatal(err)
		}
		body := map[string]any{}
		err := grokMediaInputs(body, fields, tt.edit, !tt.edit, tt.cli)
		if tt.want == "" {
			if err == nil {
				t.Error("accepted invalid input")
			}
			continue
		}
		got, _ := json.Marshal(body)
		if err != nil || string(got) != tt.want {
			t.Fatalf("got %s, %v", got, err)
		}
	}
}

func TestGrokMediaModerationError(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "imagine:content-moderated private upstream details", 400)
	}))
	defer s.Close()
	_, err := runGrokMedia(t.Context(), s.Client(), s.URL, grok.Credential{}, providerRequest{Model: "grok-imagine-image", RequestPath: "/v1/images/generations", Payload: []byte(`{"prompt":"cat"}`)}, 0)
	status, e := newGrokProviderBridge().ClassifyError(t.Context(), err, grokProviderCredential{})
	if status != 400 || e.Code != "imagine:content-moderated" || strings.Contains(e.Summary, "private") {
		t.Fatalf("unexpected error: %+v", e)
	}
}

func TestGrokVideoSubmissionVersusPolling(t *testing.T) {
	for _, status := range []int{401, 402, 403, 429, 503} {
		for _, accepted := range []bool{false, true} {
			var posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					posts.Add(1)
					if accepted {
						fmt.Fprint(w, `{"request_id":"job"}`)
						return
					}
				}
				w.WriteHeader(status)
			}))
			_, err := runGrokMedia(t.Context(), server.Client(), server.URL, grok.Credential{}, providerRequest{RequestPath: "/v1/videos/generations", Model: "grok-imagine-video", Payload: []byte(`{"prompt":"sunrise"}`)}, 0)
			server.Close()
			if err == nil {
				t.Fatal("expected rejection")
			}
			result := unaryExecutionError(t.Context(), newGrokProviderBridge(), err, grokProviderCredential{})
			if posts.Load() != 1 || result.StatusCode != status || result.DispatchState != execution.DispatchMaybeSent {
				t.Fatalf("unexpected attempt %+v", result)
			}
			if accepted && result.Error.ReplaySafety != execution.ReplaySafetyAccepted {
				t.Fatalf("poll marked replayable: %+v", result.Error)
			}
			if !accepted && status <= 403 && result.Error.ReplaySafety != execution.ReplaySafetyRejectedBeforeProcessing {
				t.Fatal("lost submission retry")
			}
		}
	}
	result := unaryExecutionError(t.Context(), newGrokProviderBridge(), grokPollError{&net.OpError{Op: "dial", Err: net.ErrClosed}}, grokProviderCredential{})
	if result.DispatchState != execution.DispatchMaybeSent || result.Error.ReplaySafety != execution.ReplaySafetyAccepted {
		t.Fatal("poll dial failure treated as unsent")
	}
}
