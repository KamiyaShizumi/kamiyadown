// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package bilibili

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

type BiliClient struct {
	SESSDATA   string
	PublicOnly bool         // Explicit unlogged-in public metadata/stream mode (no Cookie header).
	HTTPClient *http.Client // Optional injected transport for deterministic tests.
	Context    context.Context
}

// SimpleGET reuses a bounded API client; media requests use a separate timeout policy.
func (client *BiliClient) SimpleGET(rawURL string, params map[string]string) (*http.Response, error) {
	ctx := client.Context
	if ctx == nil {
		ctx = context.Background()
	}
	return client.get(ctx, rawURL, params, false, "", "")
}

func (client *BiliClient) StreamGET(ctx context.Context, rawURL string) (*http.Response, error) {
	return client.get(ctx, rawURL, nil, true, "", "")
}

// StreamRangeGET fetches a byte range [start, end] (or [start, EOF) when end < 0).
func (client *BiliClient) StreamRangeGET(ctx context.Context, rawURL string, start, end int64) (*http.Response, error) {
	rangeHeader := ""
	if start >= 0 {
		if end >= start {
			rangeHeader = fmt.Sprintf("bytes=%d-%d", start, end)
		} else {
			rangeHeader = fmt.Sprintf("bytes=%d-", start)
		}
	}
	return client.get(ctx, rawURL, nil, true, rangeHeader, "")
}

// StreamRequest performs a streaming GET with optional Range and If-Range headers.
func (client *BiliClient) StreamRequest(ctx context.Context, rawURL, rangeHeader, ifRangeHeader string) (*http.Response, error) {
	return client.get(ctx, rawURL, nil, true, rangeHeader, ifRangeHeader)
}

func (client *BiliClient) get(ctx context.Context, rawURL string, params map[string]string, stream bool, rangeHeader, ifRangeHeader string) (*http.Response, error) {
	rewrittenURL, qaRewritten := rewriteQABiliURL(rawURL)
	target, err := url.Parse(rewrittenURL)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" || target.User != nil {
		return nil, errors.New("下载链接必须为有效的 HTTP 或 HTTPS 地址")
	}
	if len(params) > 0 {
		query := target.Query()
		for key, value := range params {
			query.Set(key, value)
		}
		target.RawQuery = query.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header = client.MakeHeader()
	if rangeHeader != "" {
		request.Header.Set("Range", rangeHeader)
		if ifRangeHeader != "" {
			request.Header.Set("If-Range", ifRangeHeader)
		}
	}
	if !qaRewritten && !cookieHost(target.Hostname()) {
		request.Header.Del("Cookie")
	}
	transport := apiHTTPClient
	if stream {
		transport = mediaHTTPClient
	}
	if client.HTTPClient != nil {
		transport = client.HTTPClient
	}
	response, err := transport.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		contentRange := response.Header.Get("Content-Range")
		retryAfterRaw := response.Header.Get("Retry-After")
		retryAfter, retryAfterValid, retryAfterOverflow := parseRetryAfter(retryAfterRaw, ThrottleNow())
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		response.Body.Close()
		return nil, &HTTPStatusError{
			Code:               response.StatusCode,
			ContentRange:       contentRange,
			RetryAfter:         retryAfter,
			RetryAfterRaw:      retryAfterRaw,
			RetryAfterValid:    retryAfterValid,
			RetryAfterOverflow: retryAfterOverflow,
		}
	}
	return response, nil
}

// MakeHeader 生成请求头
func (client *BiliClient) MakeHeader() http.Header {
	header := http.Header{}
	if client.SESSDATA != "" && !client.PublicOnly {
		header.Set("Cookie", "SESSDATA="+client.SESSDATA)
	}
	header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	header.Set("Referer", "https://www.bilibili.com")
	return header
}

// CheckLogin 检查是否已经登录
func (client *BiliClient) CheckLogin() (bool, error) {
	response, err := client.SimpleGET("https://api.bilibili.com/x/space/myinfo", nil)
	if err != nil {
		return false, err
	}
	defer response.Body.Close()
	body := BaseResV2{}
	err = json.NewDecoder(response.Body).Decode(&body)
	if err != nil {
		return false, err
	}
	if body.Code != 0 {
		return false, errors.New(body.Message)
	}
	return body.Success(), nil
}

// NewQRInfo 获取登录二维码信息
func (client *BiliClient) NewQRInfo() (*QRInfo, error) {
	response, err := client.SimpleGET("https://passport.bilibili.com/x/passport-login/web/qrcode/generate", nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body := BaseResV2{}
	err = json.NewDecoder(response.Body).Decode(&body)
	if err != nil {
		return nil, err
	}
	if body.Code != 0 {
		return nil, errors.New(body.Message)
	}
	qrInfo := QRInfo{}
	err = json.Unmarshal(body.Data, &qrInfo)
	if err != nil {
		return nil, err
	}
	return &qrInfo, nil
}

func (client *BiliClient) getWbiKeyRemote() (wbiKey string, err error) {
	if client.SESSDATA == "" && !client.PublicOnly {
		return "", errors.New("SESSDATA 不能为空")
	}
	response, err := client.SimpleGET("https://api.bilibili.com/x/web-interface/nav", nil)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	body := BaseResV2{}
	if err = json.NewDecoder(response.Body).Decode(&body); err != nil {
		return "", err
	}
	var data struct {
		WbiImg struct {
			ImgURL string `json:"img_url"`
			SubURL string `json:"sub_url"`
		} `json:"wbi_img"`
	}
	if err = json.Unmarshal(body.Data, &data); err != nil {
		return "", err
	}
	match := wbiImagePattern
	imgMatch := match.FindStringSubmatch(data.WbiImg.ImgURL)
	subMatch := match.FindStringSubmatch(data.WbiImg.SubURL)
	if len(imgMatch) != 2 || len(subMatch) != 2 {
		return "", errors.New("无法解析登录校验信息，请稍后重试")
	}
	return imgMatch[1] + subMatch[1], nil
}

// GetQRStatus 获取二维码状态
func (client *BiliClient) GetQRStatus(qrKey string) (qrStatus *QRStatus, sessdata string, err error) {
	params := map[string]string{
		"qrcode_key": qrKey,
	}
	response, err := client.SimpleGET("https://passport.bilibili.com/x/passport-login/web/qrcode/poll", params)
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	body := BaseResV2{}
	err = json.NewDecoder(response.Body).Decode(&body)
	if err != nil {
		return nil, "", err
	}
	if body.Code != 0 {
		return nil, "", errors.New(body.Message)
	}
	qrStatus = &QRStatus{}
	err = json.Unmarshal(body.Data, &qrStatus)
	if err != nil {
		return nil, "", err
	}
	if qrStatus.Code != 0 {
		return qrStatus, "", nil
	}
	sessdata, err = GetCookieValue(response.Cookies(), "SESSDATA")
	if err != nil {
		return nil, "", err
	}
	return qrStatus, sessdata, nil
}

// GetCookieValue 获取指定 Name 的 Cookie 值
func GetCookieValue(cookies []*http.Cookie, name string) (string, error) {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return cookie.Value, nil
		}
	}
	return "", errors.New("cookie with name " + name + " not found")
}

// SaveSessdata 保存 SESSDATA
func SaveSessdata(db *sql.DB, sessdata string) error {
	_, err := db.Exec(`INSERT OR REPLACE INTO "field" ("name", "value") VALUES ("sessdata", ?)`, sessdata)
	return err
}

// GetSessdata 获取 SESSDATA
func GetSessdata(db *sql.DB) (string, error) {
	row := db.QueryRow(`SELECT "value" FROM "field" WHERE "name" = "sessdata"`)
	var sessdata string
	err := row.Scan(&sessdata)
	return sessdata, err
}
