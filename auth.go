package arbor

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
)

// newAuthenticator builds the chain Config.Auth names (model.md §4, §16)
// with the authenticators a composer added (WithAuthenticator) and the
// outside issuer (--identity-issuer; nil none), and returns the names in
// the order they run. users (managed identities) runs first wherever it is
// listed: it judges only its own tokens and steps aside for the rest, so
// it never shadows another authenticator. An added one runs next, named
// custom, then the outside issuer, named oidc, before jwt and local: jwt
// judges every bearer token, so an authenticator behind it would never see
// one, and the outside issuer judges only tokens naming its issuer, so it
// never shadows jwt. The root marks its own (auth.Builtin), never the
// outside issuer or an added one: the chain refuses their identity where
// only the node's own may produce it (the service audience). Each link is
// counted by rec (arbor.auth.verify), inside the mark.
func newAuthenticator(ctx context.Context, cfg Config, issuer *auth.Issuer, identities directory.Reader, added []domain.Authenticator, outside domain.Authenticator, rec *authRecorder, logger *slog.Logger) (auth.Chain, []string, error) {
	names, err := authChain(cfg.Auth)
	if err != nil {
		return auth.Chain{}, nil, err
	}
	chain := auth.Chain{Logger: logger}
	var order []string
	done := false
	addOthers := func() {
		if done {
			return
		}
		done = true
		for _, a := range added {
			chain.Links = append(chain.Links, rec.wrap("custom", a))
			order = append(order, "custom")
		}
		if outside != nil {
			chain.Links = append(chain.Links, rec.wrap(authNameOIDC, outside))
			order = append(order, authNameOIDC)
		}
	}
	for _, name := range names {
		if name != "users" {
			addOthers()
		}
		switch name {
		case "users":
			chain.Links = append(chain.Links, builtinRecorded(rec, name, auth.Users{Tokens: issuer, Identities: identities}))
		case "jwt":
			chain.Links = append(chain.Links, builtinRecorded(rec, name, auth.JWT{Verifier: issuer}))
		case "local":
			local, err := newLocal(ctx, cfg, logger)
			if err != nil {
				return auth.Chain{}, nil, err
			}
			chain.Links = append(chain.Links, builtinRecorded(rec, name, local))
		case "none":
			chain.Links = append(chain.Links, builtinRecorded(rec, name, auth.None{}))
		}
		order = append(order, name)
	}
	addOthers()
	return chain, order, nil
}

// authChain reads Config.Auth: the authenticator names in the order they
// run (empty = jwt), users hoisted to the front, duplicates dropped.
func authChain(spec string) ([]string, error) {
	if strings.TrimSpace(spec) == "" {
		spec = "jwt"
	}
	var names []string
	users := false
	for _, name := range strings.Split(spec, ",") {
		name = strings.TrimSpace(name)
		switch name {
		case "":
			continue
		case "users":
			users = true
			continue
		case "jwt", "local", "none":
		default:
			return nil, domain.Invalid("unknown authenticator", domain.FieldDetail("auth", "enum", name+" (users | jwt | local | none)"))
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if users {
		names = append([]string{"users"}, names...)
	}
	return names, nil
}

// authTiers is what a chain amounts to (model.md §4 "the four auth
// tiers"): local or none is the laptop tier (none), users is managed
// identities (local); an authenticator added with WithAuthenticator is
// custom; the outside issuer (oidc) is enterprise.
func authTiers(chain []string) []string {
	var tiers []string
	add := func(t string) {
		if !slices.Contains(tiers, t) {
			tiers = append(tiers, t)
		}
	}
	for _, name := range chain {
		switch name {
		case "local", "none":
			add(domain.AuthTierNone)
		case "users":
			add(domain.AuthTierLocal)
		case "custom":
			add(domain.AuthTierCustom)
		case authNameOIDC:
			add(domain.AuthTierEnterprise)
		}
	}
	if tiers == nil {
		tiers = []string{}
	}
	return tiers
}

// RandomCode is the production invite code: 192 random bits, base64url.
func RandomCode() (string, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// newLocal is the local profile's authenticator: a static token kept in the
// data dir (created on first use, mode 0600) when there is a data dir, and
// trusted credential-less callers on loopback when the node listens on
// loopback only.
func newLocal(ctx context.Context, cfg Config, logger *slog.Logger) (auth.Local, error) {
	l := auth.Local{TrustLoopback: listensOnLoopback(cfg.Listen)}
	if cfg.DataDir != "" || cfg.Store == "sqlite" || strings.HasPrefix(cfg.Store, "sqlite:") {
		path := filepath.Join(cfg.dataDir(), "arbor.token")
		tok, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return l, domain.Unavailable("create data dir", err)
			}
			var raw [32]byte
			if _, err := rand.Read(raw[:]); err != nil {
				return l, domain.Internal("generate local token", err)
			}
			tok = []byte(hex.EncodeToString(raw[:]))
			if err := os.WriteFile(path, tok, 0o600); err != nil {
				return l, domain.Unavailable("write local token", err)
			}
			logger.InfoContext(ctx, "local token created", slog.String("path", path))
		} else if err != nil {
			return l, domain.Unavailable("read local token", err)
		}
		l.Token = strings.TrimSpace(string(tok))
	}
	return l, nil
}

// listensOnLoopback says whether the listen address binds loopback only,
// which is what makes trusting credential-less callers safe.
func listensOnLoopback(listen string) bool {
	host, _, err := net.SplitHostPort(listen)
	if err != nil || host == "" {
		return false
	}
	return auth.IsLoopback(host)
}
