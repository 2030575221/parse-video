// MDUI inserts snackbar messages as HTML, so encode text before passing it in.
function showTextSnackbar(message, timeout = 4000) {
    const text = document.createElement("div");
    text.textContent = message;
    mdui.snackbar({ message: text.innerHTML, timeout });
}

function safeMediaURL(value) {
    if (typeof value !== "string") {
        return null;
    }
    try {
        const url = new URL(value);
        if ((url.protocol === "http:" || url.protocol === "https:") && !url.username && !url.password) {
            return url.href;
        }
    } catch {
        // The API may return empty or malformed URLs for optional media.
    }
    return null;
}

function isDouyinShareText(value) {
    const normalized = typeof value === "string" ? value.replace(/\\/g, "") : "";
    const links = normalized.match(/https?:\/\/[^\s]+/ig) || [];
    return links.some(link => {
        try {
            return ["v.douyin.com", "www.douyin.com", "www.iesdouyin.com", "haohuo.jinritemai.com"].includes(new URL(link).hostname.toLowerCase());
        } catch {
            return false;
        }
    });
}

function appendDownloadLink(container, url, label, filename) {
    if (!url) {
        return;
    }
    const link = document.createElement("a");
    link.className = "mdui-btn mdui-btn-raised";
    link.href = url;
    if (/^https?:\/\//i.test(url)) {
        link.target = "_blank";
        link.rel = "noopener";
        link.referrerPolicy = "no-referrer";
    }
    link.download = filename;
    const text = document.createElement("span");
    text.textContent = label;
    link.append(text);
    container.append(link);
    return link;
}

function renderParseResult(data, shareText = "") {
    const result = document.createDocumentFragment();
    const product = data?.product && typeof data.product === "object" ? data.product : null;
    const title = document.createElement("h4");
    title.textContent = typeof data.title === "string" ? data.title : "";
    result.append(title);
    if (product) {
        const details = document.createElement("p");
        details.className = "product-result-details";
        const values = [];
        if (typeof product.id === "string" && product.id) values.push("商品 ID：" + product.id);
        if (Number.isFinite(product.price_min) && product.price_min > 0) {
            const minimum = (product.price_min / 100).toFixed(2);
            const maximum = Number.isFinite(product.price_max) && product.price_max > 0
                ? (product.price_max / 100).toFixed(2)
                : minimum;
            values.push("价格：￥" + (minimum === maximum ? minimum : minimum + "–￥" + maximum));
        }
        if (Number.isFinite(product.sales) && product.sales > 0) values.push("已售：" + product.sales);
        if (typeof product.shop_name === "string" && product.shop_name) values.push("店铺：" + product.shop_name);
        details.textContent = values.join("　·　");
        if (values.length) result.append(details);
        const productSpecs = Array.isArray(product.product_spec) ? product.product_spec : [];
        const skuSpecInfo = Array.isArray(product.sku_spec_info) ? product.sku_spec_info : [];
        if (productSpecs.length || skuSpecInfo.length) {
            const skuSection = document.createElement("div");
            skuSection.className = "product-result-details";
            const skuHeading = document.createElement("h5");
            skuHeading.textContent = "SKU 规格数据";
            skuSection.append(skuHeading);

            for (const group of productSpecs) {
                const groupRow = document.createElement("div");
                groupRow.style.cssText = "display: flex; align-items: center; flex-wrap: wrap; gap: 0.5em; margin: 0.5em 0;";
                const groupName = document.createElement("strong");
                groupName.textContent = (group?.group_name || "规格") + "：";
                groupRow.append(groupName);
                for (const option of Array.isArray(group?.item_list) ? group.item_list : []) {
                    const optionRow = document.createElement("span");
                    optionRow.style.cssText = "display: inline-flex; align-items: center; gap: 0.25em;";
                    const imageURL = safeMediaURL(option?.image_url);
                    if (imageURL) {
                        const image = document.createElement("img");
                        image.src = imageURL;
                        image.alt = option?.item_name || "规格图";
                        image.referrerPolicy = "no-referrer";
                        image.style.cssText = "width: 36px; height: 36px; object-fit: cover;";
                        optionRow.append(image);
                    }
                    const optionName = document.createElement("span");
                    optionName.textContent = option?.item_name || "";
                    optionRow.append(optionName);
                    groupRow.append(optionRow);
                }
                skuSection.append(groupRow);
            }

            for (const sku of skuSpecInfo) {
                const skuRow = document.createElement("p");
                const selectedOptions = (Array.isArray(sku?.sku_spec) ? sku.sku_spec : []).map(group => {
                    const selected = (Array.isArray(group?.item_list) ? group.item_list : [])
                        .map(item => item?.item_name).filter(Boolean).join("/");
                    return selected ? `${group?.group_name || "规格"} ${selected}` : "";
                }).filter(Boolean).join("，");
                const skuID = sku?.id ? `SKU ${sku.id}` : "SKU";
                const skuPrice = Number.isFinite(sku?.price) && sku.price > 0 ? `　￥${(sku.price / 100).toFixed(2)}` : "";
                skuRow.textContent = [skuID, selectedOptions].filter(Boolean).join("：") + skuPrice;
                const skuImageURL = safeMediaURL(sku?.image_url);
                if (skuImageURL) {
                    const skuImage = document.createElement("img");
                    skuImage.src = skuImageURL;
                    skuImage.alt = skuID + "规格图";
                    skuImage.referrerPolicy = "no-referrer";
                    skuImage.style.cssText = "width: 48px; height: 48px; object-fit: cover; vertical-align: middle; margin-right: 0.5em;";
                    skuRow.prepend(skuImage);
                }
                skuSection.append(skuRow);
            }
            result.append(skuSection);
        }
        if (typeof product.sku_error === "string" && product.sku_error) {
            const skuWarning = document.createElement("p");
            skuWarning.className = "product-result-details";
            skuWarning.textContent = "SKU 规格获取失败：" + product.sku_error;
            result.append(skuWarning);
        }
        if (typeof product.detail_image_error === "string" && product.detail_image_error) {
            const imageWarning = document.createElement("p");
            imageWarning.className = "product-result-details";
            imageWarning.textContent = "详情图获取失败：" + product.detail_image_error;
            result.append(imageWarning);
        }
    }
    appendDownloadLink(result, safeMediaURL(data.cover_url), product ? "下载商品主图" : "下载封面", "cover");
    const directVideoURL = safeMediaURL(data.video_url);
    const videoDownloadURL = directVideoURL && isDouyinShareText(shareText)
        ? "/api/v1/douyin/download?url=" + encodeURIComponent(shareText)
        : directVideoURL;
    const videoFilename = ((typeof data.title === "string" && data.title.trim()) || "video")
        .replace(/[<>:"/\\|?*\u0000-\u001f]/g, "_") + ".mp4";
    appendDownloadLink(result, videoDownloadURL, product ? "下载商品视频" : "下载视频", videoFilename);
    appendDownloadLink(result, safeMediaURL(data.music_url), "下载音频", "audio");

    const gallery = Array.isArray(data.images) ? data.images.flatMap((item, index) => {
        const url = safeMediaURL(item?.url);
        const livePhotoURL = safeMediaURL(item?.live_photo_url);
        return url || livePhotoURL ? [{ url, livePhotoURL, number: index + 1, spec: false }] : [];
    }) : [];
    const specGallery = Array.isArray(product?.spec_images) ? product.spec_images.flatMap((item, index) => {
        const url = safeMediaURL(item?.url);
        return url ? [{ url, livePhotoURL: "", number: index + 1, spec: true }] : [];
    }) : [];
    const allProductImages = [...gallery, ...specGallery];
    if (allProductImages.length > 0) {
        const header = document.createElement("div");
        header.style.cssText = "display: flex; justify-content: space-between; align-items: center; margin-bottom: 1em;";
        const label = document.createElement("h4");
        label.style.margin = "0";
        label.textContent = product ? "商品图片" : "图集";
        header.append(label);

        const images = allProductImages.filter(item => item.url);
        if (images.length > 0) {
            const download = document.createElement("button");
            download.type = "button";
            download.className = "mdui-btn mdui-color-theme-accent mdui-ripple";
            const downloadLabel = document.createElement("span");
            downloadLabel.textContent = product ? "下载全部商品图片（" + images.length + "）" : "下载全部图片";
            download.append(downloadLabel);
            download.addEventListener("click", () => downloadAllImages(images, title.textContent));
            header.append(download);
        }
        result.append(document.createElement("hr"), header);

        const renderGallery = items => {
          for (const item of items) {
            const card = document.createElement("div");
            card.style.cssText = "display: inline-block; margin: 1em; text-align: center;";
            const links = document.createElement("div");
            links.style.marginTop = "0.5em";
            if (item.url) {
                const image = document.createElement("img");
                image.src = item.url;
                image.referrerPolicy = "no-referrer";
                image.style.cssText = "width: 160px; display: block; margin-bottom: 0.5em;";
                card.append(image);
                const imagePrefix = item.spec ? "spec_image_" : "image_";
                const imageLabel = item.spec ? "下载规格图" : "下载图片";
                const imageLink = appendDownloadLink(links, item.url, imageLabel, imagePrefix + item.number + "." + getImageExtension(item.url));
                imageLink.style.cssText = "text-transform: none; margin-right: 0.5em;";
            }
            if (item.livePhotoURL) {
                const livePhotoLink = appendDownloadLink(links, item.livePhotoURL, "下载LivePhoto", "live_photo_" + item.number + ".mp4");
                livePhotoLink.style.textTransform = "none";
            }
            card.append(links);
            result.append(card);
          }
        };
        renderGallery(gallery);
        if (specGallery.length > 0) {
            const specHeading = document.createElement("h5");
            specHeading.textContent = "商品规格图";
            result.append(specHeading);
            renderGallery(specGallery);
        }
    }

    document.querySelector(".down").replaceChildren(result);
}

async function setValue() {
    const data = document.getElementById("url").value.trim();
    if (!data) {
        showTextSnackbar("需要解析的视频地址不能为空");
        return;
    }

    let response;
    try {
        const request = await fetch("/video/share/url/parse?url=" + encodeURIComponent(data));
        response = await request.json();
    } catch {
        showTextSnackbar("解析请求失败，请稍后重试");
        return;
    }

    if (response?.code === 200 && response.data) {
        renderParseResult(response.data, data);
        showTextSnackbar("解析成功");
    } else {
        const detail = typeof response?.msg === "string" ? response.msg : "";
        showTextSnackbar("解析失败，视频不存在或者链接不正确" + (detail ? "：" + detail : ""));
    }
}

function clearInput() {
    document.getElementById("url").value = "";
}
