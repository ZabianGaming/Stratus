package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"pcloudsync/internal/pcloudapi"
	"pcloudsync/internal/pcloudapi/pcloudfake"
)

func TestAccountInfoFromUserinfo(t *testing.T) {
	f, srv := pcloudfake.New()
	defer srv.Close()
	f.Lock(func() {
		f.Info = map[string]any{"email": "owner@example.com", "emailverified": true, "premium": true,
			"premiumexpires": "Thu, 19 Mar 2027 10:00:00 +0000", "quota": 2 << 40, "usedquota": 365 << 30}
	})
	a := newAccountView()
	a.fetch = func(ctx context.Context) (pcloudapi.UserInfo, string, error) {
		c := pcloudapi.New(srv.URL, "good")
		c.MinInterval = 0
		u, err := c.Account(ctx)
		return u, "https://eapi.pcloud.com", err
	}
	got, err := a.get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r := got.(accountReply)
	want := accountReply{Email: "owner@example.com", EmailVerified: true, Plan: "Premium", PlanRenews: "2027-03-19T10:00:00Z",
		UsedBytes: 365 << 30, TotalBytes: 2 << 40, Region: "Europe"}
	if r != want {
		t.Fatalf("got %+v\nwant %+v", r, want)
	}
	a.get(context.Background())
	if n := f.Count("userinfo"); n != 1 {
		t.Fatalf("%d userinfo calls, want 1 (cached)", n)
	}
}

func TestAccountInfoWaitsLongAfterARefusedLogin(t *testing.T) {
	calls := 0
	clock := time.Now()
	a := &accountView{now: func() time.Time { return clock }, fetch: func(context.Context) (pcloudapi.UserInfo, string, error) {
		calls++
		return pcloudapi.UserInfo{}, "", &pcloudapi.APIError{Method: "userinfo", Code: 2000}
	}}
	for i := 0; i < 5; i++ {
		if _, err := a.get(context.Background()); err == nil {
			t.Fatal("no error")
		}
		clock = clock.Add(5 * time.Minute)
	}
	if calls != 1 {
		t.Fatalf("%d calls in 25 min with a refused login, want 1", calls)
	}
	clock = clock.Add(10 * time.Minute)
	a.get(context.Background())
	if calls != 2 {
		t.Fatalf("not retried after 30 min (%d calls)", calls)
	}
}

func TestAccountInfoNotSignedInSendsNothing(t *testing.T) {
	calls := 0
	a := &accountView{now: time.Now, fetch: func(context.Context) (pcloudapi.UserInfo, string, error) {
		calls++
		return pcloudapi.UserInfo{}, "", errNotSignedIn
	}}
	if _, err := a.get(context.Background()); !errors.Is(err, errNotSignedIn) {
		t.Fatal(err)
	}
	a.get(context.Background())
	if calls != 2 {
		t.Fatal("a missing login was cached; signing in must show the account at once")
	}
}

func TestPlanAndRegionNames(t *testing.T) {
	for u, want := range map[pcloudapi.UserInfo]string{{}: "Free", {Premium: true}: "Premium",
		{Premium: true, PremiumLifetime: true}: "Lifetime", {Business: true, Premium: true}: "Business"} {
		if got := planName(u); got != want {
			t.Errorf("%+v: %s, want %s", u, got, want)
		}
	}
	for base, want := range map[string]string{"https://api.pcloud.com": "United States", "https://EAPI.pcloud.com/": "Europe", "http://127.0.0.1:5000": ""} {
		if got := regionOf(base); got != want {
			t.Errorf("%s: %q, want %q", base, got, want)
		}
	}
}
