package cpa

import (
	"encoding/json"
	"net/url"
	"strings"
)

func grokImageURL(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			return "", false
		}
		v := obj["url"]
		if v == nil || string(v) == "null" {
			v = obj["image_url"]
		}
		if json.Unmarshal(v, &s) != nil {
			var nested struct{ URL string }
			if json.Unmarshal(v, &nested) != nil {
				return "", false
			}
			s = nested.URL
		}
	}
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "data:image/") {
		header, data, ok := strings.Cut(s, ",")
		return s, ok && strings.HasSuffix(header, ";base64") && data != ""
	}
	u, err := url.Parse(s)
	return s, err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil
}

// Reject unsupported or ambiguous input instead of silently submitting a text-only job.
func grokMediaInputs(body map[string]any, fields map[string]json.RawMessage, edit, video, cli bool) error {
	field := "url"
	if cli {
		field = "image_url"
	}
	var urls []string
	var key string
	for _, k := range []string{"image", "image_url", "images", "reference_images"} {
		v, ok := fields[k]
		if !ok {
			continue
		}
		if video && k == "reference_images" && (key == "image" || key == "image_url") && len(urls) == 1 {
			body["image"] = map[string]string{field: urls[0]}
			urls = nil
		} else if key != "" || (!edit && !video) || (edit && k == "reference_images") {
			return mediaStatus(400)
		}
		key = k
		items := []json.RawMessage{v}
		if k == "images" || k == "reference_images" || strings.HasPrefix(strings.TrimSpace(string(v)), "[") {
			if json.Unmarshal(v, &items) != nil || len(items) == 0 {
				return mediaStatus(400)
			}
		}
		for _, item := range items {
			s, ok := grokImageURL(item)
			if !ok {
				return mediaStatus(400)
			}
			urls = append(urls, s)
		}
	}
	if fields["mask"] != nil || fields["video"] != nil || fields["reference_audios"] != nil {
		return mediaStatus(400)
	}
	if edit {
		if len(urls) < 1 || len(urls) > 3 {
			return mediaStatus(400)
		}
		var refs []map[string]string
		for _, s := range urls {
			refs = append(refs, map[string]string{"type": "image_url", "url": s})
		}
		body["images"] = refs
	} else if video && len(urls) > 0 {
		if key == "reference_images" || len(urls) > 1 {
			var refs []map[string]string
			for _, s := range urls {
				refs = append(refs, map[string]string{field: s})
			}
			body["reference_images"] = refs
		} else {
			body["image"] = map[string]string{field: urls[0]}
		}
	}
	return nil
}
