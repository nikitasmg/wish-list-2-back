package recognition

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRecognize(t *testing.T) {
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 500, 700)), nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		status int
		answer string
		want   error
	}{
		{"product", 200, `{"title":"  Кружка Лес ","price":1290,"article":"128634721","marketplace":"Wildberries","photo":[39,72,958,610]}`, nil},
		{"ambiguous", 200, `{"title":""}`, ErrNoProduct},
		{"broken response", 200, "not JSON", ErrProvider},
		{"bad credentials", 401, "", ErrProvider},
		{"quota", 429, "", ErrBusy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer test" || r.Method != "POST" {
					t.Error("bad credentials or method")
				}
				var req struct {
					Model    string
					Messages []struct {
						Content []struct {
							Image struct{ URL string } `json:"image_url"`
						}
					}
					Format struct{ Type string } `json:"response_format"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "nvidia/nemotron-3.5-super-vl-120b-a12b" || req.Format.Type != "json_schema" || len(req.Messages) != 1 || len(req.Messages[0].Content) != 2 || !strings.HasPrefix(req.Messages[0].Content[1].Image.URL, "data:image/jpeg;base64,") {
					t.Error("bad multimodal request")
				}
				w.WriteHeader(tc.status)
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": tc.answer}}}})
			}))
			defer server.Close()
			client := New("test")
			client.endpoint = server.URL
			got, err := client.Recognize(context.Background(), photo.Bytes())
			if !errors.Is(err, tc.want) {
				t.Fatalf("error %v, want %v", err, tc.want)
			}
			if tc.want == nil && (got.Title != "Кружка Лес" || got.Price != 1290 || got.Link != "https://www.wildberries.ru/catalog/128634721/detail.aspx" || len(got.Photo) != 4) {
				t.Fatalf("unexpected result %+v", got)
			}
		})
	}
}

func TestRejectInvalidImageBeforeRequest(t *testing.T) {
	var huge bytes.Buffer
	if err := jpeg.Encode(&huge, image.NewRGBA(image.Rect(0, 0, 4096, 30)), nil); err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{nil, []byte("plain text"), huge.Bytes(), make([]byte, 2<<20+1)} {
		client := New("test")
		client.endpoint = ""
		if _, err := client.Recognize(context.Background(), data); !errors.Is(err, ErrImage) {
			t.Errorf("error %v", err)
		}
	}
}

func TestSanitizeSuggestions(t *testing.T) {
	for _, link := range []string{"javascript:alert(1)", "https://name:pass@shop.ru/", "https://", "http://shop.ru/item", "https://localhost/item", "https://bad.example\\@ok.ru"} {
		gift := Gift{Title: "Кружка", Price: -20, Link: link, Marketplace: "Wildberries", Article: "1234?q=x", Photo: []int{12, 34, 11, 1010}}
		gift.clean()
		if gift.Link != "" || gift.Price != 0 || len(gift.Photo) > 0 {
			t.Fatalf("unsafe result %+v", gift)
		}
	}
	gift := Gift{Title: "Тест", Link: "https://shop.example/gift", Marketplace: "Ozon", Article: "111111", Price: 990.50}
	gift.clean()
	if gift.Link != "https://shop.example/gift" || gift.Price != 990.50 {
		t.Fatalf("bad link or price %+v", gift)
	}
}
