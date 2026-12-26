// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package bilibili

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
)

// GetBVInfo 根据 BVID 获取视频信息
func (client *BiliClient) GetVideoInfo(bvid string) (*VideoInfo, error) {
	if client.SESSDATA == "" && !client.PublicOnly {
		return nil, errors.New("SESSDATA 不能为空")
	}
	params := map[string]string{"bvid": bvid}
	endpoint := "https://api.bilibili.com/x/web-interface/wbi/view"
	if client.PublicOnly {
		endpoint = "https://api.bilibili.com/x/web-interface/view"
	}
	response, err := client.SimpleGET(endpoint, params)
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
	bvInfo := VideoInfo{}
	err = json.Unmarshal(body.Data, &bvInfo)
	if err != nil {
		return nil, err
	}
	return &bvInfo, nil
}

// GetSeasonInfo 根据 EPID 或 SSID 获取剧集信息
func (client *BiliClient) GetSeasonInfo(epid int, ssid int) (*SeasonInfo, error) {
	if client.SESSDATA == "" {
		return nil, errors.New("SESSDATA 不能为空")
	}
	params := map[string]string{
		"ep_id":     strconv.Itoa(epid),
		"season_id": strconv.Itoa(ssid),
	}
	response, err := client.SimpleGET("https://api.bilibili.com/pgc/view/web/season", params)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body := BaseResV3{}
	err = json.NewDecoder(response.Body).Decode(&body)
	if err != nil {
		return nil, err
	}
	if body.Code != 0 {
		return nil, errors.New(body.Message)
	}
	seasonInfo := SeasonInfo{}
	err = json.Unmarshal(body.Result, &seasonInfo)
	if err != nil {
		return nil, err
	}
	return &seasonInfo, nil
}

// GetPlayInfo 根据 BVID 和 CID 获取视频播放信息
func (client *BiliClient) GetPlayInfo(bvid string, cid int) (*PlayInfo, error) {
	return client.GetPlayInfoWithOptions(nil, bvid, cid, 0)
}

// GetPlayInfoWithOptions 获取视频/番剧全规格播放信息（优先 WBI / PGC v2，优雅回退）
func (client *BiliClient) GetPlayInfoWithOptions(db *sql.DB, bvid string, cid int, epid int) (*PlayInfo, error) {
	if client.SESSDATA == "" && !client.PublicOnly {
		return nil, errors.New("SESSDATA 不能为空")
	}
	if epid > 0 {
		if info, err := client.getPGCPlayInfo(epid, cid); err == nil && info != nil && info.Dash != nil && len(info.Dash.Video) > 0 {
			info.Normalize()
			return info, nil
		}
	}
	qn := "127"
	if client.PublicOnly {
		qn = "64"
	}
	params := map[string]string{
		"bvid":     bvid,
		"cid":      strconv.Itoa(cid),
		"qn":       qn,
		"fnval":    "4048",
		"fnver":    "0",
		"fourk":    "1",
		"try_look": "1",
	}
	endpoint := "https://api.bilibili.com/x/player/playurl"
	if !client.PublicOnly && db != nil && client.HTTPClient == nil {
		if mixinKey, err := client.GetMixinKey(db); err == nil && mixinKey != "" {
			signed := WbiSign(params, mixinKey)
			signedMap := make(map[string]string, len(signed))
			for k, v := range signed {
				if len(v) > 0 {
					signedMap[k] = v[0]
				}
			}
			params = signedMap
			endpoint = "https://api.bilibili.com/x/player/wbi/playurl"
		}
	}
	response, err := client.SimpleGET(endpoint, params)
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
	playInfo := PlayInfo{}
	err = json.Unmarshal(body.Data, &playInfo)
	if err != nil {
		return nil, err
	}
	playInfo.Normalize()
	if !client.PublicOnly && db != nil && client.HTTPClient == nil {
		subs, status := client.fetchSubtitlesBestEffort(db, bvid, cid)
		playInfo.Subtitles = subs
		playInfo.SubtitleStatus = status
	}
	return &playInfo, nil
}

// fetchSubtitlesBestEffort queries the authorized player/wbi/v2 endpoint for subtitle tracks
// using the caller's existing SESSDATA. Never alters auth/cookies and never fabricates tracks.
func (client *BiliClient) fetchSubtitlesBestEffort(db *sql.DB, bvid string, cid int) ([]SubtitleTrack, string) {
	if client.SESSDATA == "" || bvid == "" || cid <= 0 {
		return nil, "unavailable"
	}
	params := map[string]string{
		"bvid": bvid,
		"cid":  strconv.Itoa(cid),
	}
	endpoint := "https://api.bilibili.com/x/player/v2"
	if db != nil {
		if mixinKey, err := client.GetMixinKey(db); err == nil && mixinKey != "" {
			signed := WbiSign(params, mixinKey)
			signedMap := make(map[string]string, len(signed))
			for k, v := range signed {
				if len(v) > 0 {
					signedMap[k] = v[0]
				}
			}
			params = signedMap
			endpoint = "https://api.bilibili.com/x/player/wbi/v2"
		}
	}
	resp, err := client.SimpleGET(endpoint, params)
	if err != nil {
		return nil, "unavailable"
	}
	defer resp.Body.Close()
	var body struct {
		Code int `json:"code"`
		Data struct {
			Subtitle struct {
				Subtitles []struct {
					Lan         string `json:"lan"`
					LanDoc      string `json:"lan_doc"`
					SubtitleURL string `json:"subtitle_url"`
					AIType      int    `json:"ai_type"`
				} `json:"subtitles"`
			} `json:"subtitle"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.Code != 0 {
		return nil, "unavailable"
	}
	var out []SubtitleTrack
	for _, s := range body.Data.Subtitle.Subtitles {
		u := strings.TrimSpace(s.SubtitleURL)
		if strings.HasPrefix(u, "//") {
			u = "https:" + u
		}
		if u == "" || (!strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://")) {
			continue
		}
		out = append(out, SubtitleTrack{
			Lan:         strings.TrimSpace(s.Lan),
			LanDoc:      strings.TrimSpace(s.LanDoc),
			SubtitleURL: u,
			IsAI:        s.AIType != 0 || strings.HasPrefix(strings.ToLower(s.Lan), "ai-"),
		})
	}
	if len(out) == 0 {
		return nil, "empty"
	}
	return out, "ok"
}

func (client *BiliClient) getPGCPlayInfo(epid int, cid int) (*PlayInfo, error) {
	params := map[string]string{
		"ep_id":    strconv.Itoa(epid),
		"cid":      strconv.Itoa(cid),
		"qn":       "127",
		"fnval":    "4048",
		"fnver":    "0",
		"fourk":    "1",
		"try_look": "1",
	}
	response, err := client.SimpleGET("https://api.bilibili.com/pgc/player/web/v2/playurl", params)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body := BaseResV3{}
	if err = json.NewDecoder(response.Body).Decode(&body); err != nil {
		return nil, err
	}
	if body.Code != 0 {
		return nil, errors.New(body.Message)
	}
	var wrapper struct {
		VideoInfo *PlayInfo `json:"video_info"`
	}
	if err = json.Unmarshal(body.Result, &wrapper); err == nil && wrapper.VideoInfo != nil {
		return wrapper.VideoInfo, nil
	}
	var direct PlayInfo
	if err = json.Unmarshal(body.Result, &direct); err != nil {
		return nil, err
	}
	return &direct, nil
}

func (client *BiliClient) GetPopularVideos() ([]VideoInfo, error) {
	if client.SESSDATA == "" {
		return nil, errors.New("SESSDATA 不能为空")
	}
	urls := []string{
		"https://api.bilibili.com/x/web-interface/popular",
		"https://api.bilibili.com/x/web-interface/popular/precious",
		"https://api.bilibili.com/x/web-interface/ranking/v2",
	}
	response, err := client.SimpleGET(urls[rand.Intn(len(urls))], nil)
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
	data := struct {
		List []VideoInfo `json:"list"`
	}{}

	err = json.Unmarshal(body.Data, &data)
	if err != nil {
		return nil, err
	}
	return data.List, nil
}

// GetSeasonsArchivesList 获取合集中的第一个视频的 BVID
func (client *BiliClient) GetSeasonsArchivesListFirstBvid(mid int, seasonId int) (string, error) {
	url := "https://api.bilibili.com/x/polymer/web-space/seasons_archives_list"
	params := map[string]string{
		"mid":       strconv.Itoa(mid),
		"season_id": strconv.Itoa(seasonId),
		"page_num":  "1",
		"page_size": "1",
	}

	response, err := client.SimpleGET(url, params)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()

	body := BaseResV2{}
	if err = json.NewDecoder(response.Body).Decode(&body); err != nil {
		return "", err
	}
	if body.Code != 0 {
		return "", errors.New(body.Message)
	}
	var data struct {
		Archives []struct {
			Bvid string `json:"bvid"`
		} `json:"archives"`
	}
	if err = json.Unmarshal(body.Data, &data); err != nil {
		return "", err
	}
	if len(data.Archives) == 0 {
		return "", errors.New("视频列表为空")
	}
	return data.Archives[0].Bvid, nil
}

func (client *BiliClient) GetFavlist(mediaId int) (*FavList, error) {
	if client.SESSDATA == "" {
		return nil, errors.New("SESSDATA 不能为空")
	}
	page := 0
	retry := 0
	allFavList := FavList{}
	for {
		favList, hasMore, err := client.GetFavlistByPage(mediaId, page, 40)
		if err != nil {
			fmt.Println(err.Error())
			if retry == 5 || strings.HasPrefix(err.Error(), "body.Code not 0") {
				return nil, err
			}
			retry++
			continue
		}
		retry = 0
		allFavList = append(allFavList, *favList...)
		if !hasMore {
			break
		}
		page++
	}
	return &allFavList, nil
}

func (client *BiliClient) GetFavlistByPage(mediaId int, page int, pageSize int) (favlist *FavList, hasMore bool, err error) {
	if client.SESSDATA == "" {
		return nil, false, errors.New("SESSDATA 不能为空")
	}
	response, err := client.SimpleGET("https://api.bilibili.com/x/v3/fav/resource/list", map[string]string{
		"media_id": strconv.Itoa(mediaId),
		"pn":       strconv.Itoa(page + 1),
		"ps":       strconv.Itoa(pageSize),
		"order":    "mtime",
		"type":     "0",
		"tid":      "0",
		"platform": "web",
	})
	if err != nil {
		return nil, false, err
	}
	defer response.Body.Close()
	body := BaseResV2{}
	if err = json.NewDecoder(response.Body).Decode(&body); err != nil {
		return nil, false, err
	}
	if body.Code != 0 {
		return nil, false, fmt.Errorf("body.Code not 0, %s", body.Message)
	}
	data := struct {
		Medias  FavList `json:"medias"`
		HasMore bool    `json:"has_more"`
	}{}
	if err = json.Unmarshal(body.Data, &data); err != nil {
		return nil, false, err
	}
	return &data.Medias, data.HasMore, nil
}
