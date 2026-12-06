package parser

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	cdpnetwork "github.com/chromedp/cdproto/network"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/tidwall/gjson"
)

const douyinProductDetailEndpoint = "https://haohuo.jinritemai.com/aweme/v2/shop/promotion/pack/h5/"
const douyinProductCookieEnv = "PARSE_VIDEO_DOUYIN_PRODUCT_COOKIE"

var errDouyinProductDetailNoData = errors.New("douyin product detail did not return product data")

var douyinProductBrowserState struct {
	sync.Mutex
	browser *douyinProductBrowser
}

type douyinProductBrowser struct {
	ctx    context.Context
	cancel func()
	slots  chan struct{}
}

type douyinProductShareDetail struct {
	Title    string `json:"title"`
	Sales    int64  `json:"sales"`
	MinPrice int64  `json:"min_price"`
	MaxPrice int64  `json:"max_price"`
	Image    struct {
		URLList []string `json:"url_list"`
	} `json:"img"`
}

const maxDouyinProductMetadataBytes = 64 << 10

func isDouyinProductURL(target *url.URL) bool {
	if target == nil || httpHostname(target) != "haohuo.jinritemai.com" {
		return false
	}
	return target.Path == "/ecommerce/trade/detail/index.html" || strings.HasPrefix(target.Path, "/views/product/")
}

func (d douYin) parseProductShareURL(ctx context.Context, productURL *url.URL) (*VideoParseInfo, error) {
	if !isDouyinProductURL(productURL) {
		return nil, errors.New("unsupported douyin product URL")
	}

	query := productURL.Query()
	productID := strings.TrimSpace(query.Get("id"))
	if productID == "" {
		productID = douyinProductIDFromSchema(query.Get("detail_schema"))
	}
	if _, err := strconv.ParseUint(productID, 10, 64); err != nil {
		return nil, errors.New("douyin product link is missing a valid product id")
	}

	shareDetail := decodeDouyinProductShareDetail(query.Get("goods_detail"))
	product := &ProductInfo{
		ID:       productID,
		PriceMin: shareDetail.MinPrice,
		PriceMax: shareDetail.MaxPrice,
		Sales:    shareDetail.Sales,
	}
	info := &VideoParseInfo{Title: strings.TrimSpace(shareDetail.Title), Product: product}
	for _, imageURL := range shareDetail.Image.URLList {
		appendDouyinProductImage(info, imageURL)
	}

	if detail, err := d.fetchDouyinProductDetail(ctx, productURL, productID); err == nil {
		if title := strings.TrimSpace(detail.Get("promotion_h5.basic_info_data.title_info.title").String()); title != "" {
			info.Title = title
		}
		info.Product.ShopName = strings.TrimSpace(detail.Get("promotion_h5.shop_info.basic_info.shop_name").String())
		if price := detail.Get("promotion_h5.basic_info_data.price_info.price.min_price").String(); info.Product.PriceMin == 0 {
			info.Product.PriceMin = parseDouyinPriceFen(price)
		}
		var gallery []ImgInfo
		for _, media := range detail.Get("promotion_h5.head_figure_data.media_list").Array() {
			switch media.Get("type").String() {
			case "image":
				specMedia := isDouyinProductSpecLabel(media.Get("name").String())
				for _, image := range media.Get("content_list").Array() {
					imageInfo := normalizeDouyinProductImageURL(image.Get("url").String())
					if imageInfo != "" {
						if specMedia {
							appendDouyinProductSpecImage(info, imageInfo)
						} else {
							gallery = append(gallery, ImgInfo{Url: imageInfo})
						}
					}
				}
			case "video":
				if info.VideoUrl == "" {
					for _, video := range media.Get("content_list").Array() {
						if videoURL := normalizeDouyinProductVideoURL(video.Get("url").String()); videoURL != "" {
							info.VideoUrl = videoURL
							break
						}
					}
				}
			}
		}
		for _, image := range collectDouyinProductSpecImages(detail) {
			appendDouyinProductSpecImage(info, image.Url)
		}
		info.Product.ProductSpec, info.Product.SKUSpecInfo = collectDouyinProductSKUData(detail)
		commonSpecGroups, commonSKUs := collectDouyinCommonSKUData(detail.Get("promotion_h5.sku_data"))
		for _, group := range commonSpecGroups {
			mergeDouyinProductSpecGroup(&info.Product.ProductSpec, group)
		}
		for _, sku := range commonSKUs {
			mergeDouyinProductSKUInfo(&info.Product.SKUSpecInfo, sku)
		}
		if skuError := strings.TrimSpace(detail.Get("sku_error").String()); skuError != "" {
			info.Product.SKUError = skuError
		}
		if len(gallery) > 0 {
			info.Images = gallery
			info.CoverUrl = gallery[0].Url
		} else if len(info.Product.SpecImages) > 0 {
			info.CoverUrl = info.Product.SpecImages[0].Url
		} else {
			info.Product.DetailImageError = "商品详情接口未返回可用图片"
		}
	} else {
		info.Product.DetailImageError = douyinProductDetailErrorMessage(err)
	}

	if info.Title == "" {
		return nil, errors.New("douyin product page did not provide a title")
	}
	if len(info.Images) > 0 && info.CoverUrl == "" {
		info.CoverUrl = info.Images[0].Url
	}
	return info, nil
}

func douyinProductDetailErrorMessage(err error) string {
	if errors.Is(err, errDouyinProductDetailNoData) {
		return "抖音商城详情接口未返回商品数据。请运行 `go run main.go login-douyin \"商品分享链接\"` 打开商品页并登录，关闭窗口后重新解析；也可配置 PARSE_VIDEO_DOUYIN_PRODUCT_COOKIE"
	}
	if strings.Contains(err.Error(), "Chrome") || strings.Contains(err.Error(), "Chromium") {
		return "无法获取商品详情图，请确认 Chrome/Chromium 已安装且可启动，并检查抖音商城网络访问"
	}
	return "无法获取商品详情图，请检查 Chrome/Chromium、网络代理和抖音商城登录状态"
}

func (d douYin) fetchDouyinProductDetail(ctx context.Context, productURL *url.URL, productID string) (gjson.Result, error) {
	browser, err := getDouyinProductBrowser()
	if err != nil {
		return gjson.Result{}, err
	}
	select {
	case browser.slots <- struct{}{}:
		defer func() { <-browser.slots }()
	case <-ctx.Done():
		return gjson.Result{}, ctx.Err()
	}

	body, err := douyinProductDetailRequestBody(productURL, productID)
	if err != nil {
		return gjson.Result{}, err
	}
	tabCtx, cancelTab := chromedp.NewContext(browser.ctx)
	defer cancelTab()
	stopRequestCancellation := context.AfterFunc(ctx, cancelTab)
	defer stopRequestCancellation()
	pageCtx, cancelPage := context.WithTimeout(tabCtx, 40*time.Second)
	defer cancelPage()
	if err := setDouyinProductCookies(pageCtx); err != nil {
		return gjson.Result{}, fmt.Errorf("设置抖音商城登录态失败: %w", err)
	}

	if err := chromedp.Run(pageCtx, chromedp.Navigate(productURL.String())); err != nil {
		if ctx.Err() != nil {
			return gjson.Result{}, ctx.Err()
		}
		return gjson.Result{}, fmt.Errorf("navigate douyin product page: %w", err)
	}
	if err := chromedp.Run(pageCtx, chromedp.WaitReady("body", chromedp.ByQuery)); err != nil {
		return gjson.Result{}, fmt.Errorf("wait for douyin product page: %w", err)
	}
	if err := chromedp.Run(pageCtx,
		chromedp.Poll(`Boolean(window.fetch && window.fetch._u && window.bdms)`, nil, chromedp.WithPollingTimeout(15*time.Second)),
	); err != nil {
		return gjson.Result{}, fmt.Errorf("wait for douyin product signer: %w", err)
	}

	verifyFP := "verify_" + d.randSeq(32)
	originType := douyinProductOriginType(productURL)
	requestQuery := "is_h5=1&is_native_h5=1&origin_type=" + url.QueryEscape(originType) + "&verifyFp=" + url.QueryEscape(verifyFP)
	requestURL := douyinProductDetailEndpoint + "?" + requestQuery
	encodedBody, err := json.Marshal(body.Encode())
	if err != nil {
		return gjson.Result{}, errors.New("encode douyin product request failed")
	}
	encodedURL, err := json.Marshal(requestURL)
	if err != nil {
		return gjson.Result{}, errors.New("encode douyin product endpoint failed")
	}
	encodedVerifyFP, err := json.Marshal(verifyFP)
	if err != nil {
		return gjson.Result{}, errors.New("encode douyin browser identifier failed")
	}
	script := fmt.Sprintf(`(async () => {
  document.cookie = "s_v_web_id=" + %s + "; path=/; SameSite=Lax";
  try {
    const response = await window.fetch(%s, {
      method: "POST",
      credentials: "include",
      headers: {"Content-Type": "application/x-www-form-urlencoded"},
      body: %s
    });
    return JSON.stringify({status: response.status, body: await response.text()});
  } catch (error) {
    return JSON.stringify({error: String(error)});
  }
})()`, string(encodedVerifyFP), string(encodedURL), string(encodedBody))

	var resultText string
	awaitPromise := func(params *cdpruntime.EvaluateParams) *cdpruntime.EvaluateParams {
		return params.WithAwaitPromise(true)
	}
	if err := chromedp.Run(pageCtx, chromedp.Evaluate(script, &resultText, awaitPromise)); err != nil {
		if ctx.Err() != nil {
			return gjson.Result{}, ctx.Err()
		}
		return gjson.Result{}, errors.New("request douyin product detail failed")
	}
	var response struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal([]byte(resultText), &response); err != nil || response.Error != "" {
		return gjson.Result{}, errors.New("read douyin product detail response failed")
	}
	if response.Status < http.StatusOK || response.Status >= http.StatusMultipleChoices {
		return gjson.Result{}, fmt.Errorf("douyin product detail returned status %d", response.Status)
	}
	if status := gjson.Get(response.Body, "status_code"); status.Exists() && status.Int() != 0 {
		return gjson.Result{}, fmt.Errorf("douyin product detail returned status code %d", status.Int())
	}
	if !gjson.Get(response.Body, "promotion_h5").Exists() {
		return gjson.Result{}, errDouyinProductDetailNoData
	}
	skuData, skuErr := d.fetchDouyinProductSKUs(pageCtx, productURL, productID)
	var document map[string]any
	if err := json.Unmarshal([]byte(response.Body), &document); err != nil {
		return gjson.Result{}, errors.New("decode douyin product detail response failed")
	}
	if promotion, ok := document["promotion_h5"].(map[string]any); ok && skuData.Exists() {
		promotion["sku_data"] = json.RawMessage(skuData.Raw)
	}
	if skuErr != nil {
		document["sku_error"] = skuErr.Error()
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return gjson.Result{}, errors.New("encode douyin product detail response failed")
	}
	return gjson.ParseBytes(encoded), nil
}

func setDouyinProductCookies(ctx context.Context) error {
	cookieHeader := strings.TrimSpace(os.Getenv(douyinProductCookieEnv))
	if cookieHeader == "" {
		return nil
	}
	if err := chromedp.Run(ctx, cdpnetwork.Enable()); err != nil {
		return err
	}
	for _, part := range strings.Split(cookieHeader, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if !ok || name == "" || strings.ContainsAny(name, " \t\r\n;=") {
			continue
		}
		err := cdpnetwork.SetCookie(name, value).
			WithURL("https://haohuo.jinritemai.com/").
			WithPath("/").
			WithSecure(true).
			Do(ctx)
		if err != nil {
			return errors.New("浏览器拒绝设置 Cookie")
		}
	}
	return nil
}

func (d douYin) fetchDouyinProductSKUs(ctx context.Context, productURL *url.URL, productID string) (gjson.Result, error) {
	query := url.Values{
		"use_new_price": {"1"},
		"product_id":    {productID},
		"promotion_id":  {douyinProductPromotionID(productURL, productID)},
		"button_type":   {"1"},
		"tag":           {"0"},
		"scene_type":    {"103"},
		"action_type":   {"3"},
		"origin_type":   {douyinProductOriginType(productURL)},
		"aid":           {"1522"},
	}
	schema := parseDouyinProductSchema(productURL.Query().Get("detail_schema"))
	if schema != nil {
		schemaValues := schema.Query()
		query.Set("item_id", validDouyinProductID(schemaValues.Get("item_id")))
		query.Set("author_id", validDouyinProductID(schemaValues.Get("kol_id")))
	}
	if query.Get("author_id") == "" {
		query.Set("author_id", validDouyinProductAuthorID(productURL))
	}
	if secAuthorID := strings.TrimSpace(productURL.Query().Get("sec_author_id")); secAuthorID != "" {
		query.Set("sec_author_id", secAuthorID)
	}
	endpoint := "/live/promotion/common_skus/?" + query.Encode()
	encodedEndpoint, err := json.Marshal(endpoint)
	if err != nil {
		return gjson.Result{}, errors.New("encode douyin SKU endpoint failed")
	}
	script := fmt.Sprintf(`(async () => {
  let timer;
  try {
    const request = (async () => {
      const response = await window.fetch(%s, {method: "GET", credentials: "include", headers: {"Accept": "application/json, text/plain, */*"}});
      return {status: response.status, body: await response.text()};
    })();
    const timeout = new Promise(resolve => { timer = setTimeout(() => resolve({timeout: true}), 5000); });
    return JSON.stringify(await Promise.race([request, timeout]));
  } catch (error) {
    return JSON.stringify({error: String(error)});
  } finally {
    clearTimeout(timer);
  }
})()`, string(encodedEndpoint))
	var resultText string
	awaitPromise := func(params *cdpruntime.EvaluateParams) *cdpruntime.EvaluateParams {
		return params.WithAwaitPromise(true)
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(script, &resultText, awaitPromise)); err != nil {
		return gjson.Result{}, errors.New("request douyin SKU data failed")
	}
	var response struct {
		Status  int    `json:"status"`
		Body    string `json:"body"`
		Error   string `json:"error"`
		Timeout bool   `json:"timeout"`
	}
	if err := json.Unmarshal([]byte(resultText), &response); err != nil || response.Error != "" {
		return gjson.Result{}, errors.New("read douyin SKU response failed")
	}
	if response.Timeout {
		return gjson.Result{}, errors.New("抖音规格接口请求超时")
	}
	if response.Status < http.StatusOK || response.Status >= http.StatusMultipleChoices {
		return gjson.Result{}, fmt.Errorf("douyin SKU endpoint returned status %d", response.Status)
	}
	result := gjson.Parse(response.Body)
	if data := result.Get("data"); data.IsObject() {
		return data, nil
	}
	message := strings.TrimSpace(result.Get("msg").String())
	if strings.Contains(message, "未登录") || strings.Contains(message, "登录") {
		return gjson.Result{}, errors.New("抖音规格接口要求登录，当前登录态缺失或已失效")
	}
	if message != "" && len([]rune(message)) <= 80 {
		return gjson.Result{}, fmt.Errorf("抖音规格接口未返回数据：%s", message)
	}
	return gjson.Result{}, errors.New("抖音规格接口未返回数据")
}

func collectDouyinProductSpecImages(promotion gjson.Result) []ImgInfo {
	var roots []gjson.Result
	collectDouyinSpecMetadataRoots(promotion, 0, &roots)

	var images []ImgInfo
	for _, root := range roots {
		collectDouyinSpecImageURLs(root, false, 0, &images)
	}
	return images
}

func collectDouyinCommonSKUData(data gjson.Result) ([]ProductSpecGroup, []ProductSKUInfo) {
	var groups []ProductSpecGroup
	for _, rawGroup := range data.Get("specs").Array() {
		if group, ok := parseDouyinProductSpecGroup(rawGroup); ok {
			mergeDouyinProductSpecGroup(&groups, group)
		}
	}

	imagesByKey := make(map[string]string)
	for _, key := range []string{"pic", "small_pic", "big_pic"} {
		data.Get(key).ForEach(func(name, value gjson.Result) bool {
			var images []ImgInfo
			collectDouyinSpecImageURLs(value, true, 0, &images)
			if len(images) > 0 {
				imagesByKey[name.String()] = images[0].Url
			}
			return true
		})
	}
	for groupIndex := range groups {
		for optionIndex := range groups[groupIndex].ItemList {
			option := &groups[groupIndex].ItemList[optionIndex]
			if option.ImageURL == "" {
				option.ImageURL = imagesByKey[option.ID]
			}
		}
	}

	var skus []ProductSKUInfo
	data.Get("skus").ForEach(func(key, value gjson.Result) bool {
		skuKey := strings.TrimSpace(key.String())
		sku := ProductSKUInfo{
			ID:           firstDouyinProductString(value, "sku_id", "id"),
			Price:        parseDouyinPriceFen(firstDouyinProductString(value, "price", "sale_price", "discount_price")),
			MerchantCode: firstDouyinProductString(value, "sku_merchant_code", "merchant_code", "sku_code"),
		}
		var images []ImgInfo
		collectDouyinSpecImageURLs(value, false, 0, &images)
		if len(images) > 0 {
			sku.ImageURL = images[0].Url
		}
		if sku.ImageURL == "" {
			for _, imageKey := range []string{skuKey, sku.ID} {
				if imageKey != "" && imagesByKey[imageKey] != "" {
					sku.ImageURL = imagesByKey[imageKey]
					break
				}
			}
		}

		selectedIDs := strings.Split(skuKey, "_")
		for _, group := range groups {
			for _, option := range group.ItemList {
				if option.ID == "" {
					continue
				}
				for _, selectedID := range selectedIDs {
					if option.ID == selectedID {
						sku.SKUSpec = append(sku.SKUSpec, ProductSpecGroup{
							GroupName: group.GroupName,
							ItemList:  []ProductSpecOption{option},
						})
						if sku.ImageURL == "" {
							sku.ImageURL = option.ImageURL
						}
						break
					}
				}
			}
		}
		if sku.ID != "" || len(sku.SKUSpec) > 0 {
			skus = append(skus, sku)
		}
		return true
	})
	return groups, skus
}

func collectDouyinProductSKUData(detail gjson.Result) ([]ProductSpecGroup, []ProductSKUInfo) {
	var roots []gjson.Result
	collectDouyinSpecMetadataRoots(detail, 0, &roots)

	var productSpecs []ProductSpecGroup
	var skuSpecs []ProductSKUInfo
	for _, root := range roots {
		collectDouyinSKUData(root, 0, &productSpecs, &skuSpecs)
	}
	return productSpecs, skuSpecs
}

func collectDouyinSKUData(value gjson.Result, depth int, productSpecs *[]ProductSpecGroup, skuSpecs *[]ProductSKUInfo) {
	if depth > 16 {
		return
	}
	if value.IsArray() {
		for _, child := range value.Array() {
			collectDouyinSKUData(child, depth+1, productSpecs, skuSpecs)
		}
		return
	}
	if value.IsObject() {
		if group, ok := parseDouyinProductSpecGroup(value); ok {
			mergeDouyinProductSpecGroup(productSpecs, group)
		}
		if sku, ok := parseDouyinProductSKUInfo(value); ok {
			mergeDouyinProductSKUInfo(skuSpecs, sku)
		}
		value.ForEach(func(_, child gjson.Result) bool {
			collectDouyinSKUData(child, depth+1, productSpecs, skuSpecs)
			return true
		})
		return
	}
	if value.Type == gjson.String {
		encoded := strings.TrimSpace(value.String())
		if strings.HasPrefix(encoded, "{") || strings.HasPrefix(encoded, "[") {
			nested := gjson.Parse(encoded)
			if nested.IsObject() || nested.IsArray() {
				collectDouyinSKUData(nested, depth+1, productSpecs, skuSpecs)
			}
		}
	}
}

func parseDouyinProductSpecGroup(value gjson.Result) (ProductSpecGroup, bool) {
	name := firstDouyinProductString(value, "group_name", "spec_name", "name")
	items := firstDouyinProductArray(value, "item_list", "spec_items", "options", "items", "list", "values")
	if name == "" || !items.Exists() || !items.IsArray() {
		return ProductSpecGroup{}, false
	}
	group := ProductSpecGroup{GroupName: name}
	for _, item := range items.Array() {
		itemName := firstDouyinProductString(item, "item_name", "name", "value", "spec_value")
		if itemName == "" && item.Type == gjson.String {
			itemName = item.String()
		}
		if itemName == "" {
			continue
		}
		option := ProductSpecOption{
			ID:       firstDouyinProductString(item, "item_id", "spec_id", "value_id", "id"),
			ItemName: itemName,
		}
		var images []ImgInfo
		collectDouyinSpecImageURLs(item, false, 0, &images)
		if len(images) > 0 {
			option.ImageURL = images[0].Url
		}
		group.ItemList = append(group.ItemList, option)
	}
	return group, len(group.ItemList) > 0
}

func parseDouyinProductSKUInfo(value gjson.Result) (ProductSKUInfo, bool) {
	specs := firstDouyinProductArray(value, "sku_spec", "specs", "spec_values", "specifications")
	skuID := firstDouyinProductString(value, "sku_id", "skuId")
	if skuID == "" && specs.Exists() && specs.IsArray() {
		skuID = firstDouyinProductString(value, "id")
	}
	sku := ProductSKUInfo{
		ID:           skuID,
		Price:        parseDouyinPriceFen(firstDouyinProductString(value, "price", "sale_price", "discount_price")),
		MerchantCode: firstDouyinProductString(value, "sku_merchant_code", "merchant_code", "sku_code"),
	}
	for _, key := range []string{"sku_image", "sku_img", "image_url", "img_url", "image", "img", "pic"} {
		var images []ImgInfo
		collectDouyinSpecImageURLs(value.Get(key), true, 0, &images)
		if len(images) > 0 {
			sku.ImageURL = images[0].Url
			break
		}
	}
	if specs.Exists() && specs.IsArray() {
		for _, spec := range specs.Array() {
			if group, ok := parseDouyinProductSpecGroup(spec); ok {
				sku.SKUSpec = append(sku.SKUSpec, group)
			}
		}
	}
	return sku, len(sku.SKUSpec) > 0 || (firstDouyinProductString(value, "sku_id", "skuId") != "" && sku.ImageURL != "")
}

func firstDouyinProductString(value gjson.Result, keys ...string) string {
	for _, key := range keys {
		result := value.Get(key)
		switch result.Type {
		case gjson.String:
			if text := strings.TrimSpace(result.String()); text != "" {
				return text
			}
		case gjson.Number:
			if result.Raw != "" {
				return result.Raw
			}
		}
	}
	return ""
}

func firstDouyinProductArray(value gjson.Result, keys ...string) gjson.Result {
	for _, key := range keys {
		result := value.Get(key)
		if result.Exists() && result.IsArray() {
			return result
		}
	}
	return gjson.Result{}
}

func mergeDouyinProductSpecGroup(groups *[]ProductSpecGroup, incoming ProductSpecGroup) {
	for groupIndex := range *groups {
		group := &(*groups)[groupIndex]
		if group.GroupName != incoming.GroupName {
			continue
		}
		for _, option := range incoming.ItemList {
			merged := false
			for optionIndex := range group.ItemList {
				existing := &group.ItemList[optionIndex]
				if (option.ID != "" && existing.ID == option.ID) || existing.ItemName == option.ItemName {
					if existing.ImageURL == "" {
						existing.ImageURL = option.ImageURL
					}
					merged = true
					break
				}
			}
			if !merged {
				group.ItemList = append(group.ItemList, option)
			}
		}
		return
	}
	*groups = append(*groups, incoming)
}

func mergeDouyinProductSKUInfo(skus *[]ProductSKUInfo, incoming ProductSKUInfo) {
	for index := range *skus {
		existing := &(*skus)[index]
		if incoming.ID != "" && existing.ID == incoming.ID {
			if existing.Price == 0 {
				existing.Price = incoming.Price
			}
			if existing.MerchantCode == "" {
				existing.MerchantCode = incoming.MerchantCode
			}
			if existing.ImageURL == "" {
				existing.ImageURL = incoming.ImageURL
			}
			if len(existing.SKUSpec) == 0 {
				existing.SKUSpec = incoming.SKUSpec
			}
			return
		}
	}
	*skus = append(*skus, incoming)
}

func collectDouyinSpecMetadataRoots(value gjson.Result, depth int, roots *[]gjson.Result) {
	if depth > 10 {
		return
	}
	if value.IsArray() {
		for _, child := range value.Array() {
			collectDouyinSpecMetadataRoots(child, depth+1, roots)
		}
		return
	}
	if !value.IsObject() {
		return
	}
	value.ForEach(func(key, child gjson.Result) bool {
		name := strings.ToLower(key.String())
		if isDouyinSpecMetadataKey(name) {
			*roots = append(*roots, child)
			return true
		}
		// Product gallery and review images are not SKU images. Avoid scanning those
		// branches while looking for platform-specific spec metadata.
		if name != "head_figure_data" && name != "comment_data" {
			collectDouyinSpecMetadataRoots(child, depth+1, roots)
		}
		return true
	})
}

func isDouyinSpecMetadataKey(name string) bool {
	return strings.Contains(name, "sku") || strings.Contains(name, "spec") || strings.Contains(name, "variant")
}

func collectDouyinSpecImageURLs(value gjson.Result, imageContext bool, depth int, images *[]ImgInfo) {
	if depth > 16 {
		return
	}
	if value.IsArray() {
		for _, child := range value.Array() {
			collectDouyinSpecImageURLs(child, imageContext, depth+1, images)
		}
		return
	}
	if value.IsObject() {
		value.ForEach(func(key, child gjson.Result) bool {
			name := strings.ToLower(key.String())
			childImageContext := imageContext || isDouyinSpecImageKey(name)
			collectDouyinSpecImageURLs(child, childImageContext, depth+1, images)
			return true
		})
		return
	}
	if value.Type != gjson.String {
		return
	}
	if imageContext {
		if imageURL := normalizeDouyinProductImageURL(value.String()); imageURL != "" {
			*images = append(*images, ImgInfo{Url: imageURL})
		}
		return
	}
	encoded := strings.TrimSpace(value.String())
	if strings.HasPrefix(encoded, "{") || strings.HasPrefix(encoded, "[") {
		nested := gjson.Parse(encoded)
		if nested.IsObject() || nested.IsArray() {
			collectDouyinSpecImageURLs(nested, false, depth+1, images)
		}
	}
}

func isDouyinSpecImageKey(name string) bool {
	if strings.Contains(name, "sku") && (strings.Contains(name, "image") || strings.Contains(name, "img") || strings.Contains(name, "pic")) {
		return true
	}
	if strings.Contains(name, "url") && (strings.Contains(name, "image") || strings.Contains(name, "img") || strings.Contains(name, "pic") || strings.Contains(name, "photo")) {
		return true
	}
	switch name {
	case "image", "images", "img", "imgs", "pic", "pics", "picture", "pictures", "photo", "photos", "url_list", "image_list", "img_list":
		return true
	default:
		return false
	}
}

func isDouyinProductSpecLabel(label string) bool {
	label = strings.ToLower(strings.TrimSpace(label))
	for _, marker := range []string{"sku", "spec", "variant", "规格", "尺码", "颜色", "色号", "款式", "型号", "尺寸"} {
		if strings.Contains(label, marker) {
			return true
		}
	}
	return false
}

func appendDouyinProductSpecImage(info *VideoParseInfo, rawURL string) {
	imageURL := normalizeDouyinProductImageURL(rawURL)
	if imageURL == "" {
		return
	}
	parsed, _ := url.Parse(imageURL)
	for _, existing := range info.Images {
		existingURL, _ := url.Parse(existing.Url)
		if existingURL != nil && existingURL.Path == parsed.Path {
			return
		}
	}
	for _, existing := range info.Product.SpecImages {
		existingURL, _ := url.Parse(existing.Url)
		if existingURL != nil && existingURL.Path == parsed.Path {
			return
		}
	}
	info.Product.SpecImages = append(info.Product.SpecImages, ImgInfo{Url: imageURL})
}

func getDouyinProductBrowser() (*douyinProductBrowser, error) {
	douyinProductBrowserState.Lock()
	defer douyinProductBrowserState.Unlock()
	if douyinProductBrowserState.browser != nil {
		return douyinProductBrowserState.browser, nil
	}

	chromePath, err := findDouyinChromePath()
	if err != nil {
		return nil, err
	}
	profileDir, err := douyinProductProfileDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建抖音商城浏览器配置目录失败: %w", err)
	}
	options := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	options = append(options,
		chromedp.ExecPath(chromePath),
		chromedp.UserDataDir(profileDir),
		chromedp.Headless,
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
	)
	if proxy, ok := proxyURL.Load().(string); ok && proxy != "" {
		options = append(options, chromedp.ProxyServer(proxy))
	}
	allocatorCtx, cancelAllocator := chromedp.NewExecAllocator(context.Background(), options...)
	browserCtx, cancelBrowser := chromedp.NewContext(allocatorCtx)
	if err := chromedp.Run(browserCtx); err != nil {
		cancelBrowser()
		cancelAllocator()
		return nil, errors.New("启动 Chrome 失败，请先关闭抖音商城专用登录窗口后重试")
	}
	browser := &douyinProductBrowser{
		ctx: browserCtx,
		cancel: func() {
			cancelBrowser()
			cancelAllocator()
		},
		slots: make(chan struct{}, 1),
	}
	douyinProductBrowserState.browser = browser
	return browser, nil
}

// OpenDouyinProductLoginWindow opens Chrome with the same persistent profile used by product parsing.
func OpenDouyinProductLoginWindow(shareURL string) (string, error) {
	chromePath, err := findDouyinChromePath()
	if err != nil {
		return "", err
	}
	targetURL, err := douyinProductLoginTargetURL(shareURL)
	if err != nil {
		return "", err
	}
	profileDir, err := douyinProductProfileDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return "", fmt.Errorf("创建抖音商城浏览器配置目录失败: %w", err)
	}
	args := []string{
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-mode",
		"--new-window",
		targetURL,
	}
	if proxy, ok := proxyURL.Load().(string); ok && proxy != "" {
		args = append(args, "--proxy-server="+proxy)
	}
	command := exec.Command(chromePath, args...)
	if err := command.Start(); err != nil {
		return "", fmt.Errorf("打开抖音商城专用 Chrome 窗口失败: %w", err)
	}
	if err := command.Process.Release(); err != nil {
		return "", fmt.Errorf("释放 Chrome 启动进程失败: %w", err)
	}
	return profileDir, nil
}

func douyinProductLoginTargetURL(rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "https://www.douyin.com/", nil
	}
	target, err := url.Parse(rawURL)
	if err != nil || target.Scheme != "https" || target.User != nil || (target.Port() != "" && target.Port() != "443") {
		return "", errors.New("登录链接必须是有效的 HTTPS 抖音商品分享链接")
	}
	if target.Hostname() == "v.douyin.com" && strings.HasPrefix(target.Path, "/") {
		return target.String(), nil
	}
	if isDouyinProductURL(target) {
		return target.String(), nil
	}
	return "", errors.New("登录链接仅支持 v.douyin.com 分享链接或 haohuo.jinritemai.com 商品链接")
}

func douyinProductProfileDir() (string, error) {
	profileDir := strings.TrimSpace(os.Getenv("PARSE_VIDEO_DOUYIN_PROFILE_DIR"))
	if profileDir == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("获取用户配置目录失败: %w", err)
		}
		profileDir = filepath.Join(configDir, "parse-video", "douyin-product-profile")
	}
	return filepath.Abs(profileDir)
}

// CloseDouyinProductBrowser releases the headless browser used for product detail requests.
func CloseDouyinProductBrowser() {
	douyinProductBrowserState.Lock()
	browser := douyinProductBrowserState.browser
	douyinProductBrowserState.browser = nil
	douyinProductBrowserState.Unlock()
	if browser != nil {
		browser.cancel()
	}
}

func findDouyinChromePath() (string, error) {
	if configured := strings.TrimSpace(os.Getenv("PARSE_VIDEO_CHROME_PATH")); configured != "" {
		if _, err := os.Stat(configured); err == nil {
			return configured, nil
		}
		return "", errors.New("PARSE_VIDEO_CHROME_PATH 指向的浏览器不存在")
	}
	for _, name := range []string{"chrome.exe", "chromium.exe", "chrome", "chromium"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")} {
		if strings.TrimSpace(root) == "" {
			continue
		}
		for _, relative := range []string{
			filepath.Join("Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join("Chromium", "Application", "chrome.exe"),
		} {
			path := filepath.Join(root, relative)
			if _, err := os.Stat(path); err == nil {
				return path, nil
			}
		}
	}
	return "", errors.New("未找到 Chrome 或 Chromium，请设置 PARSE_VIDEO_CHROME_PATH")
}

func douyinProductDetailRequestBody(productURL *url.URL, productID string) (url.Values, error) {
	var schema *url.URL
	if productURL != nil {
		schema = parseDouyinProductSchema(productURL.Query().Get("detail_schema"))
	}
	var schemaValues url.Values
	if schema != nil {
		schemaValues = schema.Query()
	}
	promotionID := douyinProductPromotionID(productURL, productID)
	itemID := validDouyinProductID(schemaValues.Get("item_id"))
	if itemID == "" {
		itemID = "0"
	}

	requestAdditions := strings.TrimSpace(schemaValues.Get("request_additions"))
	if requestAdditions == "" {
		requestAdditions = `{"from_internal_feed":"false","cps_track":"","marketing_channel":"","ecom_scene_id":""}`
	}
	additionFields := map[string]string{}
	if err := json.Unmarshal([]byte(requestAdditions), &additionFields); err != nil {
		return nil, errors.New("douyin product link contains invalid request additions")
	}
	uiParams, err := json.Marshal(map[string]any{
		"source_page":             fallbackDouyinProductValue(schemaValues.Get("source_page"), "copy"),
		"from_live":               false,
		"from_video":              nil,
		"source_method":           "guess_you_like",
		"carrier_source":          "xtab_homepage",
		"three_d_log_data":        nil,
		"follow_status":           nil,
		"which_account":           nil,
		"ad_log_extra":            nil,
		"from_group_id":           nil,
		"bolt_param":              nil,
		"transition_tracker_data": nil,
		"request_additions":       requestAdditions,
		"selected_ids":            nil,
		"window_reposition":       nil,
		"is_short_screen":         nil,
		"full_mode":               true,
	})
	if err != nil {
		return nil, errors.New("build douyin product request parameters failed")
	}

	metaParam := defaultDouyinProductMetaParam()
	if schema != nil {
		if encoded := schemaValues.Get("meta_params"); encoded != "" {
			if decoded, decodeErr := decodeDouyinProductMetaParam(encoded); decodeErr == nil {
				metaParam = decoded
			}
		}
	}
	if len(metaParam) > maxDouyinProductMetadataBytes {
		return nil, errors.New("douyin product metadata is too large")
	}

	authorID := ""
	if schema != nil {
		authorID = schemaValues.Get("kol_id")
	}
	if authorID == "" && productURL != nil {
		authorID = strings.SplitN(productURL.Query().Get("origin_id"), "_", 2)[0]
	}
	if _, err := strconv.ParseUint(authorID, 10, 64); err != nil {
		authorID = ""
	}

	sourcePage := fallbackDouyinProductValue(schemaValues.Get("source_page"), "copy")
	enterFrom := fallbackDouyinProductValue(schemaValues.Get("enter_from"), sourcePage)
	body := url.Values{
		"ui_params":          {string(uiParams)},
		"use_new_price":      {"1"},
		"is_h5":              {"1"},
		"bff_type":           {"2"},
		"is_in_app":          {"0"},
		"origin_type":        {douyinProductOriginType(productURL)},
		"promotion_ids":      {productID},
		"item_id":            {itemID},
		"meta_param":         {metaParam},
		"source_page":        {sourcePage},
		"request_additions":  {requestAdditions},
		"author_id":          {authorID},
		"isFromVideo":        {"false"},
		"ec_s":               {schemaValues.Get("ec_s")},
		"ec_promotion_id":    {promotionID},
		"enter_from":         {enterFrom},
		"enable_timing":      {"true"},
		"from_internal_feed": {fallbackDouyinProductValue(additionFields["from_internal_feed"], "false")},
		"cps_track":          {additionFields["cps_track"]},
		"marketing_channel":  {additionFields["marketing_channel"]},
		"ecom_scene_id":      {additionFields["ecom_scene_id"]},
		"is_new_h5_bff":      {"1"},
	}
	return body, nil
}

func douyinProductOriginType(productURL *url.URL) string {
	if productURL != nil {
		if originType := strings.TrimSpace(productURL.Query().Get("h5_origin_type")); originType != "" {
			return originType
		}
	}
	return "detail_share_v2"
}

func douyinProductPromotionID(productURL *url.URL, productID string) string {
	if productURL == nil {
		return productID
	}
	if schema := parseDouyinProductSchema(productURL.Query().Get("detail_schema")); schema != nil {
		if promotionID := validDouyinProductID(schema.Query().Get("promotion_id")); promotionID != "" {
			return promotionID
		}
	}
	if promotionID := validDouyinProductID(productURL.Query().Get("promotion_id")); promotionID != "" {
		return promotionID
	}
	return productID
}

func validDouyinProductID(value string) string {
	value = strings.TrimSpace(value)
	if _, err := strconv.ParseUint(value, 10, 64); err != nil {
		return ""
	}
	return value
}

func validDouyinProductAuthorID(productURL *url.URL) string {
	if productURL == nil {
		return ""
	}
	authorID := strings.SplitN(productURL.Query().Get("origin_id"), "_", 2)[0]
	return validDouyinProductID(authorID)
}

func parseDouyinProductSchema(raw string) *url.URL {
	for range 4 {
		if strings.HasPrefix(raw, "sslocal://") {
			schema, err := url.Parse(raw)
			if err == nil && schema.Host == "ec_goods_detail" {
				return schema
			}
			return nil
		}
		decoded, err := url.QueryUnescape(raw)
		if err != nil || decoded == raw {
			break
		}
		raw = decoded
	}
	return nil
}

func decodeDouyinProductMetaParam(encoded string) (string, error) {
	if len(encoded) == 0 || len(encoded) > maxDouyinProductMetadataBytes*2 {
		return "", errors.New("invalid douyin product metadata size")
	}
	encoded = strings.ReplaceAll(encoded, " ", "+")
	var compressed []byte
	var err error
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		compressed, err = encoding.DecodeString(encoded)
		if err == nil {
			break
		}
	}
	if err != nil || len(compressed) > maxDouyinProductMetadataBytes {
		return "", errors.New("decode douyin product metadata failed")
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return "", errors.New("open douyin product metadata failed")
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, maxDouyinProductMetadataBytes+1))
	if err != nil || len(data) > maxDouyinProductMetadataBytes || !json.Valid(data) {
		return "", errors.New("read douyin product metadata failed")
	}
	return string(data), nil
}

func defaultDouyinProductMetaParam() string {
	metaParam, _ := json.Marshal(map[string]any{
		"need_shop_category":             false,
		"small_video_id":                 "",
		"personal_extra":                 nil,
		"qpon_meta":                      map[string]string{"token": "", "ad_id": "", "req_id": "", "cid": ""},
		"promotion_dispense_passthrough": nil,
		"enter_from":                     "homepage_bottom_tab",
		"is_ad_traffic":                  false,
		"is_star_atlas":                  false,
		"small_video_type":               "",
		"warehouse_list_id":              nil,
	})
	return string(metaParam)
}

func fallbackDouyinProductValue(value, fallback string) string {
	if strings.TrimSpace(value) != "" {
		return value
	}
	return fallback
}

func decodeDouyinProductShareDetail(encoded string) douyinProductShareDetail {
	for range 4 {
		var detail douyinProductShareDetail
		if err := json.Unmarshal([]byte(encoded), &detail); err == nil {
			return detail
		}
		decoded, err := url.QueryUnescape(encoded)
		if err != nil || decoded == encoded {
			break
		}
		encoded = decoded
	}
	return douyinProductShareDetail{}
}

func douyinProductIDFromSchema(schema string) string {
	for range 4 {
		if strings.HasPrefix(schema, "sslocal://") {
			if target, err := url.Parse(schema); err == nil {
				for _, key := range []string{"product_id", "promotion_id", "id"} {
					if id := strings.TrimSpace(target.Query().Get(key)); id != "" {
						return id
					}
				}
			}
		}
		decoded, err := url.QueryUnescape(schema)
		if err != nil || decoded == schema {
			break
		}
		schema = decoded
	}
	return ""
}

func appendDouyinProductImage(info *VideoParseInfo, rawURL string) {
	imageURL := normalizeDouyinProductImageURL(rawURL)
	if imageURL == "" {
		return
	}
	parsed, _ := url.Parse(imageURL)
	for _, existing := range info.Images {
		existingURL, _ := url.Parse(existing.Url)
		if existingURL != nil && existingURL.Path == parsed.Path {
			return
		}
	}
	info.Images = append(info.Images, ImgInfo{Url: imageURL})
}

func normalizeDouyinProductImageURL(rawURL string) string {
	target, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || target.User != nil || target.Host == "" {
		return ""
	}
	if target.Scheme != "https" && target.Scheme != "http" {
		return ""
	}
	if !hostMatches(httpHostname(target), "ecombdimg.com") {
		return ""
	}
	target.Scheme = "https"
	return target.String()
}

func normalizeDouyinProductVideoURL(rawURL string) string {
	target, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || target.User != nil || target.Scheme != "https" || httpHostname(target) == "" {
		return ""
	}
	host := httpHostname(target)
	if !hostMatches(host, "zjcdn.com") && !hostMatches(host, "douyinvod.com") {
		return ""
	}
	return target.String()
}

func parseDouyinPriceFen(raw string) int64 {
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || value < 0 {
		return 0
	}
	return value
}
