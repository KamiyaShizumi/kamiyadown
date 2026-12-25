package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"
)

type AuthRequiredError struct {
	Message string
}

func (e *AuthRequiredError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "需要登录哔哩哔哩账号"
}

type QRLoginOptions struct {
	Force         bool
	ForceQRTTY    bool
	PollInterval  time.Duration
	MaxRefresh    int
	NoColor       bool
	InvertQR      bool
	CommandName   string
}

type QRLoginResult struct {
	LoggedIn        bool `json:"logged_in"`
	AlreadyLoggedIn bool `json:"already_logged_in,omitempty"`
	Refreshes       int  `json:"refreshes,omitempty"`
	Status          string `json:"status"`
}

func (r *Runner) checkLogin(ctx context.Context) (bool, error) {
	useLAN := r.useLANWorkbench()
	api, err := r.client.DoJSON(ctx, useLAN, "GET", "/api/checkLogin", nil, nil, nil)
	if err != nil {
		var authErr *AuthRequiredError
		if errors.As(err, &authErr) {
			if useLAN {
				msg := authErr.Message
				if msg == "" {
					msg = "局域网会话未授权；请先在当前会话执行 lan workbench consent"
				}
				return false, &AuthRequiredError{Message: msg}
			}
			return false, nil
		}
		return false, err
	}
	return api.Success, nil
}

func (r *Runner) ensureLoggedIn(ctx context.Context, cmd string) error {
	useLAN := r.useLANWorkbench()
	ok, err := r.checkLogin(ctx)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	if useLAN {
		return &AuthRequiredError{Message: "主机尚未登录哔哩哔哩账号，请先在主机端登录"}
	}
	if !r.isInteractive() {
		return &AuthRequiredError{Message: "需要登录哔哩哔哩账号；请在交互终端运行 kdown auth login 扫码登录，或通过 GUI 登录后重试"}
	}
	fmt.Fprintln(r.env.Stderr, "检测到尚未登录哔哩哔哩，正在启动终端扫码登录…")
	res, err := r.runQRLogin(ctx, QRLoginOptions{
		CommandName:  cmd,
		PollInterval: 1500 * time.Millisecond,
		MaxRefresh:   2,
		NoColor:      r.global.NoColor,
		InvertQR:     r.global.InvertQR,
	})
	if err != nil {
		return err
	}
	if !res.LoggedIn {
		return &AuthRequiredError{Message: "登录未完成"}
	}
	return nil
}

func (r *Runner) runQRLogin(ctx context.Context, opt QRLoginOptions) (*QRLoginResult, error) {
	if !opt.Force {
		loggedIn, err := r.checkLogin(ctx)
		if err != nil {
			return nil, err
		}
		if loggedIn {
			return &QRLoginResult{
				LoggedIn:        true,
				AlreadyLoggedIn: true,
				Status:          "already_logged_in",
			}, nil
		}
	}

	if !opt.ForceQRTTY && !r.isInteractive() {
		return nil, &AuthRequiredError{
			Message: "当前为非交互模式，无法展示终端二维码；请在交互终端运行 kdown auth login 或在 GUI 中扫码登录",
		}
	}

	pollInterval := opt.PollInterval
	if pollInterval <= 0 {
		pollInterval = 1500 * time.Millisecond
	}
	maxRefresh := opt.MaxRefresh
	if maxRefresh < 0 {
		maxRefresh = 0
	}

	refreshes := 0
	for {
		var qrData struct {
			Key    string   `json:"key"`
			Image  string   `json:"image"`
			Matrix []string `json:"matrix"`
		}
		q := url.Values{"matrix": {"1"}}
		api, err := r.client.DoJSON(ctx, false, "GET", "/api/getQRInfo", q, nil, &qrData)
		if err != nil {
			return nil, err
		}
		if !api.Success || qrData.Key == "" || len(qrData.Matrix) == 0 {
			msg := api.Message
			if msg == "" {
				msg = "无法获取终端二维码矩阵"
			}
			return nil, errors.New(msg)
		}

		rendered, err := RenderTerminalQR(qrData.Matrix, QROptions{
			ANSI:   !opt.NoColor && !r.env.NoColorEnv,
			Invert: opt.InvertQR,
			Margin: 2,
		})
		if err != nil {
			return nil, err
		}
		if refreshes == 0 {
			fmt.Fprintln(r.env.Stderr, "请使用手机哔哩哔哩 App 扫描下方二维码登录（按 Ctrl-C 取消）：")
		} else {
			fmt.Fprintf(r.env.Stderr, "二维码已刷新（第 %d 次），请重新扫码：\n", refreshes)
		}
		fmt.Fprint(r.env.Stderr, rendered)

		lastState := ""
		for {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(pollInterval):
			}

			var stData struct {
				Code   int    `json:"code"`
				Status string `json:"status"`
			}
			pq := url.Values{"key": {qrData.Key}}
			stAPI, err := r.client.DoJSON(ctx, false, "GET", "/api/getQRStatus", pq, nil, &stData)
			if err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return nil, err
				}
				return nil, err
			}
			if stAPI.Success {
				fmt.Fprintln(r.env.Stderr, "登录成功，已与 GUI 共享登录状态。")
				return &QRLoginResult{
					LoggedIn:  true,
					Refreshes: refreshes,
					Status:    "confirmed",
				}, nil
			}
			switch stData.Status {
			case "waiting":
				if lastState != "waiting" {
					fmt.Fprintln(r.env.Stderr, "等待扫码…")
					lastState = "waiting"
				}
			case "scanned":
				if lastState != "scanned" {
					fmt.Fprintln(r.env.Stderr, "已扫码，请在手机哔哩哔哩 App 中点击确认…")
					lastState = "scanned"
				}
			case "expired":
				fmt.Fprintln(r.env.Stderr, "二维码已过期。")
				if refreshes < maxRefresh {
					refreshes++
					goto nextQR
				}
				return nil, errors.New("二维码已过期，已达最大刷新次数，请重试 kdown auth login")
			default:
				if stAPI.Message != "" && stAPI.Message != lastState {
					fmt.Fprintf(r.env.Stderr, "扫码状态：%s\n", RedactSecrets(stAPI.Message))
					lastState = stAPI.Message
				}
			}
		}
	nextQR:
	}
}
