package parser

import "testing"

func TestNormalizeDouyinProductVideoURL(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want string
	}{
		{
			name: "Douyin product CDN",
			url:  "https://v3-dy-o.zjcdn.com/video/sample.mp4?token=temporary",
			want: "https://v3-dy-o.zjcdn.com/video/sample.mp4?token=temporary",
		},
		{
			name: "Douyin video CDN",
			url:  "https://v1.douyinvod.com/video/sample.mp4",
			want: "https://v1.douyinvod.com/video/sample.mp4",
		},
		{name: "HTTP is rejected", url: "http://v3-dy-o.zjcdn.com/video/sample.mp4"},
		{name: "untrusted suffix is rejected", url: "https://zjcdn.com.example.com/video/sample.mp4"},
		{name: "URL credentials are rejected", url: "https://user@v3-dy-o.zjcdn.com/video/sample.mp4"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := normalizeDouyinProductVideoURL(test.url); got != test.want {
				t.Errorf("normalizeDouyinProductVideoURL(%q) = %q, want %q", test.url, got, test.want)
			}
		})
	}
}
