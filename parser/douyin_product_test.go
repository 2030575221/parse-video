package parser

import (
	"reflect"
	"testing"

	"github.com/tidwall/gjson"
)

func TestCollectDouyinProductSpecImages(t *testing.T) {
	response := gjson.Parse(`{
		"promotion_h5": {
			"head_figure_data": {
				"media_list": [{
					"name": "商品",
					"type": "image",
					"content_list": [{"url": "https://p3-item.ecombdimg.com/gallery.webp"}]
				}]
			},
			"page_meta": {
				"common_meta": {
					"sku_spec_info": [{
						"sku_spec": [{"group_name": "颜色", "item_list": [{"item_name": "黑色", "img": {"url": "https://p3-item.ecombdimg.com/black.webp"}}]}]
					}]
				},
				"sku_meta": {
					"sku_mappings": [{"spec_image_url": "https://p3-item.ecombdimg.com/white.webp"}]
				},
				"sku_info": {"sku_image": "https://p3-item.ecombdimg.com/red.webp"},
				"sku_data": "{\"spec_info\":[{\"img\":{\"url\":\"https://p3-item.ecombdimg.com/green.webp\"}}]}"
			}
		}
	}`)

	got := collectDouyinProductSpecImages(response)
	var gotURLs []string
	for _, image := range got {
		gotURLs = append(gotURLs, image.Url)
	}
	want := []string{
		"https://p3-item.ecombdimg.com/black.webp",
		"https://p3-item.ecombdimg.com/white.webp",
		"https://p3-item.ecombdimg.com/red.webp",
		"https://p3-item.ecombdimg.com/green.webp",
	}
	if !reflect.DeepEqual(gotURLs, want) {
		t.Fatalf("collectDouyinProductSpecImages() = %v, want %v", gotURLs, want)
	}
}

func TestIsDouyinProductSpecLabel(t *testing.T) {
	for _, label := range []string{"尺码", "颜色", "规格图", "SKU"} {
		if !isDouyinProductSpecLabel(label) {
			t.Errorf("isDouyinProductSpecLabel(%q) = false, want true", label)
		}
	}
	if isDouyinProductSpecLabel("商品") {
		t.Error(`isDouyinProductSpecLabel("商品") = true, want false`)
	}
}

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
