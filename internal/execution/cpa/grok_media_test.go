package cpa

import (
	"encoding/json"
	"fmt"
	"gpt-load/internal/subscription/providers/grok"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestGrokMediaGeneration(t *testing.T) {
	var polls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic" || r.Header.Get("x-userid") != "example" {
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
