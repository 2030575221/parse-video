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

func TestCollectDouyinProductSKUData(t *testing.T) {
	response := gjson.Parse(`{
		"promotion_h5": {
			"page_meta": {
				"common_meta": {
					"product_spec": [
						{"group_name": "颜色", "item_list": [
							{"item_name": "黑色", "img": {"url": "https://p3-item.ecombdimg.com/black.webp"}},
							{"item_name": "白色", "image": {"url": "https://p3-item.ecombdimg.com/white.webp"}}
						]},
						{"group_name": "尺码", "item_list": [
							{"item_name": "M", "id": "size-m"},
							{"item_name": "L", "id": "size-l"}
						]}
					],
					"sku_spec_info": [
						{"sku_id": "sku-black-m", "price": 4990, "sku_image": {"url": "https://p3-item.ecombdimg.com/sku-black.webp"}, "sku_spec": [
							{"group_name": "颜色", "item_list": [{"item_name": "黑色", "img": {"url": "https://p3-item.ecombdimg.com/black.webp"}}]},
							{"group_name": "尺码", "item_list": [{"item_name": "M", "id": "size-m"}]}
						]},
						{"sku_id": "sku-white-l", "price": 5090, "sku_spec": [
							{"group_name": "颜色", "item_list": [{"item_name": "白色", "img": {"url": "https://p3-item.ecombdimg.com/white.webp"}}]},
							{"group_name": "尺码", "item_list": [{"item_name": "L", "id": "size-l"}]}
						]}
					]
				}
			}
		}
	}`)

	productSpecs, skuSpecs := collectDouyinProductSKUData(response)
	if len(productSpecs) != 2 || productSpecs[0].GroupName != "颜色" || len(productSpecs[0].ItemList) != 2 {
		t.Fatalf("collectDouyinProductSKUData() product specs = %+v", productSpecs)
	}
	if productSpecs[0].ItemList[0].ImageURL != "https://p3-item.ecombdimg.com/black.webp" {
		t.Errorf("black option image = %q", productSpecs[0].ItemList[0].ImageURL)
	}
	if len(skuSpecs) != 2 || skuSpecs[0].ID != "sku-black-m" || skuSpecs[0].Price != 4990 || len(skuSpecs[0].SKUSpec) != 2 {
		t.Fatalf("collectDouyinProductSKUData() SKU specs = %+v", skuSpecs)
	}
	if skuSpecs[0].ImageURL != "https://p3-item.ecombdimg.com/sku-black.webp" {
		t.Errorf("black SKU image = %q", skuSpecs[0].ImageURL)
	}
	if skuSpecs[1].SKUSpec[0].ItemList[0].ImageURL != "https://p3-item.ecombdimg.com/white.webp" {
		t.Errorf("white SKU option image = %q", skuSpecs[1].SKUSpec[0].ItemList[0].ImageURL)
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
