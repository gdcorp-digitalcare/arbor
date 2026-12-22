package secrets

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// DefaultGrace is how long a rotation keeps the previous value readable
// when the node sets nothing (--secret-grace).
const DefaultGrace = 5 * time.Minute

// MaxValueBytes bounds one secret's value: a token, a key, a connection's
// token record as JSON.
const MaxValueBytes = 64 << 10

// writeAttempts is how many times a put or a rotation re-reads and tries
// again when another writer was first.
const writeAttempts = 5

// Plane is the secret plane's operations over its Store: every value
// sealed by the cipher under its scope on the way in, opened on the way
// out, and never answered by a read (Get and List give the record's
// metadata, domain.SecretRecord). The resolver chain (Chain) and the
// envelope cipher's keys are its readers.
type Plane struct {
	Store  Store
	Cipher domain.Cipher // nil = domain.IdentityCipher
	Clock  domain.Clock
	Grace  time.Duration // a rotation's previous value is readable this long; 0 = DefaultGrace

	changed func(Change) // the chain's cache drop, set by NewChain
}

func (p *Plane) cipher() domain.Cipher {
	if p.Cipher == nil {
		return domain.IdentityCipher{}
	}
	return p.Cipher
}

func (p *Plane) grace() time.Duration {
	if p.Grace <= 0 {
		return DefaultGrace
	}
	return p.Grace
}

func (p *Plane) tell(c Change) {
	if p.changed != nil {
		p.changed(c)
	}
}

// checkRecord is a secret's scope, name and value as a write takes them.
func checkRecord(scope domain.ScopeKey, name string, value *string) error {
	var details []domain.Detail
	if !scope.Valid() {
		details = append(details, domain.FieldDetail("scope", "format", "a scope is env, app/<app>, app/<app>/partition/<key> or app/<app>/participant/<subject>"))
	}
	if !domain.ValidSecretName(name) {
		details = append(details, domain.FieldDetail("name", "format", "a secret's name matches "+domain.SecretNamePattern))
	}
	// a write under an app's scope names an app, so its name follows the
	// one rule; a read of a scope is a lookup and asks nothing (value nil)
	if value != nil && scope.Valid() && scope.Kind() != domain.ScopeEnv {
		if d := domain.AppNameDetail(scope.App()); d != nil {
			details = append(details, *d)
		}
	}
	if value != nil {
		switch {
		case *value == "":
			details = append(details, domain.FieldDetail("value", "required", "a secret has a value"))
		case len(*value) > MaxValueBytes:
			details = append(details, domain.FieldDetail("value", "max_bytes", "a secret's value is at most 64 KiB"))
		}
	}
	if len(details) > 0 {
		return domain.Invalid("invalid secret", details...)
	}
	return nil
}

// checkSecretRecord is checkRecord for a write of a secret: a name the node
// keeps for itself (domain.NodeSecretNames) is refused at every scope, so
// no secret a reference reads ever holds one. A delete is not a write and
// stays allowed, to clear what an older database holds.
func checkSecretRecord(scope domain.ScopeKey, name string, value *string) error {
	if err := checkRecord(scope, name, value); err != nil {
		return err
	}
	if domain.NodeOwnedSecretName(name) {
		return domain.Invalid("a secret's name is not one the node keeps for itself",
			domain.FieldDetail("name", "node_owned", "the names "+strings.Join(domain.NodeSecretNames(), ", ")+" are the node's own"))
	}
	return nil
}

// Put stores value as the secret name at scope: a new record at version
// 1, or the record's next version (a put replaces; the previous value is
// not kept, which is what Rotate is for).
func (p *Plane) Put(ctx context.Context, scope domain.ScopeKey, name, value, by string) (domain.SecretRecord, error) {
	return p.write(ctx, scope, name, value, by, false)
}

// Rotate stores value as the next version of an existing secret and keeps
// the one it replaces readable for the grace window (Open), so a request in
// flight with the old value does not fail; not_found.secret when there is
// no record to rotate.
func (p *Plane) Rotate(ctx context.Context, scope domain.ScopeKey, name, value, by string) (domain.SecretRecord, error) {
	return p.write(ctx, scope, name, value, by, true)
}

// PutIf stores value as the secret name at scope only when the record is
// at version (0: there is none), once, with no retry: of two writers
// expecting the same version exactly one wins, the other CodeVersion. Like
// Put it keeps no previous value. A record written only if absent (the
// token source's fleet keys) is PutIf at 0.
func (p *Plane) PutIf(ctx context.Context, scope domain.ScopeKey, name, value, by string, version int) (domain.SecretRecord, error) {
	if err := checkSecretRecord(scope, name, &value); err != nil {
		return domain.SecretRecord{}, err
	}
	if version < 0 {
		return domain.SecretRecord{}, domain.Invalid("a version is 0 or above", domain.FieldDetail("version", "range", "0 for a record that is not there"))
	}
	now := p.Clock.Now().UTC()
	next := Record{Scope: scope, Kind: KindSecret, Name: name, Version: version + 1, CreatedAt: now, CreatedBy: by}
	if version > 0 {
		cur, err := p.Store.Get(ctx, scope, KindSecret, name)
		switch {
		case domain.HasCode(err, domain.CodeSecretNotFound):
			return domain.SecretRecord{}, StaleVersion(scope, KindSecret, name, version)
		case err != nil:
			return domain.SecretRecord{}, err
		case cur.Version != version:
			return domain.SecretRecord{}, StaleVersion(scope, KindSecret, name, version)
		}
		next.CreatedAt, next.CreatedBy, next.RotatedAt, next.RotatedBy = cur.CreatedAt, cur.CreatedBy, now, by
	}
	env, err := p.cipher().Encrypt(ctx, scope, RecordID(scope, KindSecret, name), []byte(value))
	if err != nil {
		return domain.SecretRecord{}, err
	}
	next.Envelope = env
	if err := p.Store.Write(ctx, next, version); err != nil {
		return domain.SecretRecord{}, err
	}
	p.tell(Change{Scope: scope, Kind: KindSecret, Name: name})
	return next.Meta(), nil
}

func (p *Plane) write(ctx context.Context, scope domain.ScopeKey, name, value, by string, rotate bool) (domain.SecretRecord, error) {
	if err := checkSecretRecord(scope, name, &value); err != nil {
		return domain.SecretRecord{}, err
	}
	var err error
	for range writeAttempts {
		var rec Record
		if rec, err = p.writeOnce(ctx, scope, name, value, by, rotate); !domain.HasCode(err, CodeVersion) {
			if err != nil {
				return domain.SecretRecord{}, err
			}
			p.tell(Change{Scope: scope, Kind: KindSecret, Name: name})
			return rec.Meta(), nil
		}
	}
	return domain.SecretRecord{}, err
}

func (p *Plane) writeOnce(ctx context.Context, scope domain.ScopeKey, name, value, by string, rotate bool) (Record, error) {
	now := p.Clock.Now().UTC()
	cur, err := p.Store.Get(ctx, scope, KindSecret, name)
	exists := err == nil
	switch {
	case domain.HasCode(err, domain.CodeSecretNotFound):
		if rotate {
			return Record{}, err
		}
	case err != nil:
		return Record{}, err
	}
	env, err := p.cipher().Encrypt(ctx, scope, RecordID(scope, KindSecret, name), []byte(value))
	if err != nil {
		return Record{}, err
	}
	next := Record{Scope: scope, Kind: KindSecret, Name: name, Envelope: env, Version: 1, CreatedAt: now, CreatedBy: by}
	prev := 0
	if exists {
		prev = cur.Version
		next.Version, next.CreatedAt, next.CreatedBy = cur.Version+1, cur.CreatedAt, cur.CreatedBy
		next.RotatedAt, next.RotatedBy = now, by
		if rotate {
			next.Previous = &Prior{Envelope: cur.Envelope, Version: cur.Version, Until: now.Add(p.grace())}
		}
	}
	if err := p.Store.Write(ctx, next, prev); err != nil {
		return Record{}, err
	}
	return next, nil
}

// Get is a secret's record without its value.
func (p *Plane) Get(ctx context.Context, scope domain.ScopeKey, name string) (domain.SecretRecord, error) {
	if err := checkRecord(scope, name, nil); err != nil {
		return domain.SecretRecord{}, err
	}
	r, err := p.Store.Get(ctx, scope, KindSecret, name)
	if err != nil {
		return domain.SecretRecord{}, err
	}
	return p.live(r).Meta(), nil
}

// List is the secrets at scope (and, under, every scope below it), their
// records without values; never nil.
func (p *Plane) List(ctx context.Context, scope domain.ScopeKey, under bool) ([]domain.SecretRecord, error) {
	if err := scope.Check("scope"); err != nil {
		return nil, err
	}
	rs, err := p.Store.List(ctx, Filter{Scope: scope, Under: under, Kind: KindSecret})
	if err != nil {
		return nil, err
	}
	out := make([]domain.SecretRecord, 0, len(rs))
	for _, r := range rs {
		out = append(out, p.live(r).Meta())
	}
	return out, nil
}

// live drops a previous value whose grace is over from what is answered.
func (p *Plane) live(r Record) Record {
	if r.Previous != nil && !p.Clock.Now().Before(r.Previous.Until) {
		r.Previous = nil
	}
	return r
}

// Delete removes a secret and says whether there was one.
func (p *Plane) Delete(ctx context.Context, scope domain.ScopeKey, name string) (bool, error) {
	if err := checkRecord(scope, name, nil); err != nil {
		return false, err
	}
	ok, err := p.Store.Delete(ctx, scope, KindSecret, name)
	if err == nil && ok {
		p.tell(Change{Scope: scope, Kind: KindSecret, Name: name})
	}
	return ok, err
}

// Value is a secret's current value and version: the chain's read, never
// an edge's.
func (p *Plane) Value(ctx context.Context, scope domain.ScopeKey, name string) (string, int, error) {
	r, err := p.Store.Get(ctx, scope, KindSecret, name)
	if err != nil {
		return "", 0, err
	}
	v, err := p.open(ctx, r.Scope, r.Name, r.Envelope)
	return v, r.Version, err
}

// Open is one version of a secret: the current one, or the one a rotation
// replaced while its grace lasts; not_found.secret_version otherwise.
func (p *Plane) Open(ctx context.Context, scope domain.ScopeKey, name string, version int) (string, error) {
	r, err := p.Store.Get(ctx, scope, KindSecret, name)
	if err != nil {
		return "", err
	}
	r = p.live(r)
	switch {
	case r.Version == version:
		return p.open(ctx, scope, name, r.Envelope)
	case r.Previous != nil && r.Previous.Version == version:
		return p.open(ctx, scope, name, r.Previous.Envelope)
	}
	return "", domain.New("not_found.secret_version", "secret "+name+" at "+string(scope)+" has no readable version "+strconv.Itoa(version)).WithRetryable(false)
}

func (p *Plane) open(ctx context.Context, scope domain.ScopeKey, name string, e domain.Envelope) (string, error) {
	return p.openKind(ctx, scope, KindSecret, name, e)
}

func (p *Plane) openKind(ctx context.Context, scope domain.ScopeKey, kind Kind, name string, e domain.Envelope) (string, error) {
	b, err := p.cipher().Decrypt(ctx, scope, RecordID(scope, kind, name), e)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Erase removes every record at scope and below it and, when the cipher
// is a domain.Destroyer, destroys the scope's key and every key under it
// first, so what a backup or an archive still holds sealed under them
// never opens again (erase is key destruction).
func (p *Plane) Erase(ctx context.Context, scope domain.ScopeKey) (domain.ScopeErased, error) {
	out := domain.ScopeErased{Scope: scope}
	if err := scope.Check("scope"); err != nil {
		return out, err
	}
	rs, err := p.Store.List(ctx, Filter{Scope: scope, Under: true, Kind: KindSecret})
	if err != nil {
		return out, err
	}
	if d, ok := p.cipher().(domain.Destroyer); ok {
		if err := d.Destroy(ctx, scope); err != nil {
			return out, err
		}
		out.KeyDestroyed = true
	}
	if _, err := p.Store.DeleteUnder(ctx, scope); err != nil {
		return out, err
	}
	out.Secrets = len(rs)
	p.tell(Change{Scope: scope})
	return out, nil
}

// The node's own records (docs/model.md §5.6): what the node keeps for
// itself in the plane, at the environment scope, as the kind KindNode. The
// fleet's keys are these. They are sealed as every secret is, and are
// read, written, listed and deleted by these four operations alone: the
// chain reads KindSecret, so no reference reaches one, and the secret
// operations above never see them.

func checkNodeRecord(name string, value *string) error {
	if err := checkRecord(domain.EnvScope(), name, value); err != nil {
		return err
	}
	if !domain.NodeOwnedSecretName(name) {
		return domain.Invalid("a node record's name is one the node reserves",
			domain.FieldDetail("name", "format", "one of "+strings.Join(domain.NodeSecretNames(), ", ")))
	}
	return nil
}

// NodeValue is a node record's current value and version; not_found.secret
// when there is none. Nothing is cached: a change is read at once.
func (p *Plane) NodeValue(ctx context.Context, name string) (string, int, error) {
	if err := checkNodeRecord(name, nil); err != nil {
		return "", 0, err
	}
	r, err := p.Store.Get(ctx, domain.EnvScope(), KindNode, name)
	if err != nil {
		return "", 0, err
	}
	v, err := p.openKind(ctx, r.Scope, KindNode, r.Name, r.Envelope)
	return v, r.Version, err
}

// NodePutIf stores value as the node record name only when the record is at
// version (0: there is none), once, with no retry: of two writers expecting
// the same version exactly one wins, the other CodeVersion.
func (p *Plane) NodePutIf(ctx context.Context, name, value, by string, version int) (domain.SecretRecord, error) {
	if err := checkNodeRecord(name, &value); err != nil {
		return domain.SecretRecord{}, err
	}
	if version < 0 {
		return domain.SecretRecord{}, domain.Invalid("a version is 0 or above", domain.FieldDetail("version", "range", "0 for a record that is not there"))
	}
	scope := domain.EnvScope()
	now := p.Clock.Now().UTC()
	next := Record{Scope: scope, Kind: KindNode, Name: name, Version: version + 1, CreatedAt: now, CreatedBy: by}
	if version > 0 {
		cur, err := p.Store.Get(ctx, scope, KindNode, name)
		switch {
		case domain.HasCode(err, domain.CodeSecretNotFound):
			return domain.SecretRecord{}, StaleVersion(scope, KindNode, name, version)
		case err != nil:
			return domain.SecretRecord{}, err
		case cur.Version != version:
			return domain.SecretRecord{}, StaleVersion(scope, KindNode, name, version)
		}
		next.CreatedAt, next.CreatedBy, next.RotatedAt, next.RotatedBy = cur.CreatedAt, cur.CreatedBy, now, by
	}
	env, err := p.cipher().Encrypt(ctx, scope, RecordID(scope, KindNode, name), []byte(value))
	if err != nil {
		return domain.SecretRecord{}, err
	}
	next.Envelope = env
	if err := p.Store.Write(ctx, next, version); err != nil {
		return domain.SecretRecord{}, err
	}
	p.tell(Change{Scope: scope, Kind: KindNode, Name: name})
	return next.Meta(), nil
}

// NodeList is the node's records, without values; never nil.
func (p *Plane) NodeList(ctx context.Context) ([]domain.SecretRecord, error) {
	rs, err := p.Store.List(ctx, Filter{Scope: domain.EnvScope(), Kind: KindNode})
	if err != nil {
		return nil, err
	}
	out := make([]domain.SecretRecord, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Meta())
	}
	return out, nil
}

// NodeDelete removes a node record and says whether there was one.
func (p *Plane) NodeDelete(ctx context.Context, name string) (bool, error) {
	if err := checkNodeRecord(name, nil); err != nil {
		return false, err
	}
	ok, err := p.Store.Delete(ctx, domain.EnvScope(), KindNode, name)
	if err == nil && ok {
		p.tell(Change{Scope: domain.EnvScope(), Kind: KindNode, Name: name})
	}
	return ok, err
}
