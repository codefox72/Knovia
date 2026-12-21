package knovia

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const identityTimeout = 10 * time.Second

// Authorization is performed by the browser. All server-side requests go
// only to these preconfigured HTTPS destinations, including key retrieval.
type providerTransport struct {
	base                 http.RoundTripper
	token, keys, profile string
}

func (tr providerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	target := r.URL.String()
	if target != tr.token && target != tr.keys && target != tr.profile {
		return nil, errors.New("unexpected identity endpoint")
	}
	res, err := tr.base.RoundTrip(r)
	if err == nil {
		res.Body = http.MaxBytesReader(nil, res.Body, 1<<20)
	}
	return res, err
}

func (p *identityProvider) initProtocol(base http.RoundTripper) {
	tr := providerTransport{base: base, token: p.client.Endpoint.TokenURL, keys: p.JWKSURL}
	if p.Type == "github" {
		tr.profile = "https://api.github.com/user"
	}
	p.httpClient = &http.Client{Transport: tr, Timeout: identityTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if p.Type == "oidc" {
		ctx := oidc.ClientContext(context.Background(), p.httpClient)
		p.verifier = oidc.NewVerifier(p.Issuer, oidc.NewRemoteKeySet(ctx, p.JWKSURL), &oidc.Config{ClientID: p.ClientID})
	}
}

func (p *identityProvider) authorize(f identityFlow) string {
	options := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(f.verifier)}
	if p.Type == "oidc" {
		options = append(options, oidc.Nonce(f.nonce))
	}
	return p.client.AuthCodeURL(f.state, options...)
}

type identityOutcome uint8

const (
	identityGrantRejected identityOutcome = iota
	identityProviderFault
	identityVerified
)

// Upstream responses, codes and tokens must never escape this function, even
// via an error returned to the HTTP logger. Return only a verified subject
// and the coarse outcome needed to distinguish rejected grants from faults.
func (p *identityProvider) subject(ctx context.Context, f identityFlow, code string) (string, identityOutcome) {
	ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, p.httpClient), identityTimeout)
	defer cancel()
	tok, err := p.client.Exchange(ctx, code, oauth2.VerifierOption(f.verifier))
	if err != nil {
		var rejected *oauth2.RetrieveError
		if errors.As(err, &rejected) {
			// GitHub can report bad_verification_code in an HTTP 200 response.
			switch rejected.ErrorCode {
			case "invalid_grant", "bad_verification_code", "access_denied", "expired_token":
				return "", identityGrantRejected
			}
		}
		return "", identityProviderFault
	}
	if p.Type == "oidc" {
		raw, _ := tok.Extra("id_token").(string)
		verified, err := p.verifier.Verify(ctx, raw)
		if err != nil || verified.Issuer != p.Issuer || verified.Nonce != f.nonce || len(verified.Audience) != 1 {
			return "", identityProviderFault
		}
		if strings.TrimSpace(verified.Subject) == "" || len(verified.Subject) > 255 || verified.IssuedAt.IsZero() || verified.IssuedAt.After(time.Now().Add(time.Minute)) {
			return "", identityProviderFault
		}
		var extra struct {
			AuthorizedParty string `json:"azp"`
		}
		if err = verified.Claims(&extra); err != nil || (extra.AuthorizedParty != "" && extra.AuthorizedParty != p.ClientID) {
			return "", identityProviderFault
		}
		return verified.Subject, identityVerified
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/user", nil)
	if err != nil {
		return "", identityProviderFault
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return "", identityProviderFault
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", identityProviderFault
	}
	data, err := io.ReadAll(resp.Body)
	var profile struct {
		ID int64 `json:"id"`
	}
	if err != nil || json.Unmarshal(data, &profile) != nil || profile.ID <= 0 {
		return "", identityProviderFault
	}
	return strconv.FormatInt(profile.ID, 10), identityVerified
}
