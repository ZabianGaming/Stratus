package main

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"pcloudsync/internal/pcloudapi"
)

// accountView answers the dashboard's Account page (ADR-0021): who is signed
// in, the plan, storage and data region, from one pCloud userinfo call. The
// reply is cached; a refused login is remembered for 30 minutes so the page
// never sends repeated invalid-token traffic (it gets the IP blocked). A new
// sign-in or sign-out restarts the core, which starts with an empty cache.
type accountView struct {
	mu    sync.Mutex
	fetch func(ctx context.Context) (pcloudapi.UserInfo, string, error) // info, API base
	now   func() time.Time
	reply *accountReply
	err   error
	at    time.Time
}

type accountReply struct {
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Plan          string `json:"plan"`                  // Free, Premium, Lifetime, Business
	PlanRenews    string `json:"plan_renews,omitempty"` // RFC 3339, Premium only
	UsedBytes     int64  `json:"used_bytes"`
	TotalBytes    int64  `json:"total_bytes"`
	Region        string `json:"region,omitempty"` // "United States" / "Europe"
}

const (
	accountTTL      = 10 * time.Minute
	accountErrTTL   = time.Minute
	accountLoginTTL = 30 * time.Minute
)

func newAccountView() *accountView {
	return &accountView{now: time.Now, fetch: func(ctx context.Context) (pcloudapi.UserInfo, string, error) {
		cfg := loadSettings()
		base, token, err := apiBase(cfg, cfg.Remote)
		if err != nil {
			return pcloudapi.UserInfo{}, "", errNotSignedIn
		}
		u, err := pcloudapi.New(base, token).Account(ctx)
		return u, base, err
	}}
}

var errNotSignedIn = errors.New("sign in to pCloud first")

func (a *accountView) get(ctx context.Context) (any, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if !a.at.IsZero() {
		ttl := accountTTL
		if a.err != nil {
			ttl = accountErrTTL
			if isLoginRefused(a.err) {
				ttl = accountLoginTTL
			}
		}
		if now.Sub(a.at) < ttl {
			if a.err != nil {
				return nil, a.err
			}
			return *a.reply, nil
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	u, base, err := a.fetch(cctx)
	a.at = now
	if err != nil {
		a.reply, a.err = nil, err
		if err == errNotSignedIn {
			a.at = time.Time{} // nothing was sent; check again next time
		}
		return nil, err
	}
	r := accountReply{Email: u.Email, EmailVerified: u.EmailVerified, Plan: planName(u),
		UsedBytes: u.UsedQuota, TotalBytes: u.Quota, Region: regionOf(base)}
	if r.Plan == "Premium" {
		if t, err := time.Parse(time.RFC1123Z, u.PremiumExpires); err == nil {
			r.PlanRenews = t.UTC().Format(time.RFC3339)
		}
	}
	a.reply, a.err = &r, nil
	return r, nil
}

func isLoginRefused(err error) bool {
	var ae *pcloudapi.APIError
	return pcloudapi.IsLoginNeeded(err) || (errors.As(err, &ae) && ae.Code == 2094)
}

func planName(u pcloudapi.UserInfo) string {
	switch {
	case u.Business:
		return "Business"
	case u.PremiumLifetime:
		return "Lifetime"
	case u.Premium:
		return "Premium"
	}
	return "Free"
}

// regionOf names the data region from the API host the login was issued
// for (api = United States, eapi = Europe); "" for any other host.
func regionOf(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Hostname()) {
	case "api.pcloud.com":
		return "United States"
	case "eapi.pcloud.com":
		return "Europe"
	}
	return ""
}
