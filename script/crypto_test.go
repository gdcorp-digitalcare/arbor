package script_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/script"
)

func TestCryptoSHA256(t *testing.T) {
	f := newFixture(t, func(o *script.Options) { o.Modules = testModules(t) })
	f.imports = []string{"arbor:crypto"}
	s := moduleStatus(t, f, requireBundle(`
		const { sha256 } = mods['arbor:crypto'];
		const out = { abc: sha256('abc'), empty: sha256(''), bytes: sha256(new Uint8Array([97, 98, 99])) };
		try { sha256(); } catch (e) { out.missing = String(e); }
		try { sha256(42); } catch (e) { out.number = String(e); }
		return out;
	`, "arbor:crypto"))
	assert.Equal(t, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", s["abc"])
	assert.Equal(t, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", s["empty"])
	assert.Equal(t, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", s["bytes"])
	assert.Contains(t, s["missing"], "TypeError")
	assert.Contains(t, s["number"], "TypeError")
}

// RFC 4231 test case 2: key "Jefe", data "what do ya want for nothing?".
const rfc4231Case2 = "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843"

func TestCryptoHMACWithAPlainKeyOrAKeyHandle(t *testing.T) {
	f := newFixture(t, func(o *script.Options) { o.Modules = testModules(t) })
	f.imports = []string{"arbor:crypto", "arbor:test"} // what the bundle imports, pinned
	s := moduleStatus(t, f, requireBundle(`
		const { hmacSha256 } = mods['arbor:crypto'];
		const k = mods['arbor:test'].key();
		const out = {
			plain: hmacSha256('Jefe', 'what do ya want for nothing?'),
			bytes: hmacSha256(new Uint8Array([74, 101, 102, 101]), 'what do ya want for nothing?'),
			handle: hmacSha256(k, 'what do ya want for nothing?'),
			str: String(k), json: JSON.stringify({ k }),
		};
		try { hmacSha256({ not: 'a key' }, 'x'); } catch (e) { out.object = String(e); }
		try { hmacSha256('k'); } catch (e) { out.missing = String(e); }
		return out;
	`, "arbor:crypto", "arbor:test"))
	assert.Equal(t, rfc4231Case2, s["plain"])
	assert.Equal(t, rfc4231Case2, s["bytes"])
	assert.Equal(t, rfc4231Case2, s["handle"], "a key handle minted by Go works without the bytes entering JS")
	assert.Equal(t, "[key:jefe]", s["str"])
	assert.Equal(t, `{"k":"[key:jefe]"}`, s["json"])
	assert.NotContains(t, s["str"], "Jefe")
	assert.Contains(t, s["object"], "TypeError")
	assert.Contains(t, s["missing"], "TypeError")
}

func TestCryptoRandomUUIDComesFromTheInjectedIDGen(t *testing.T) {
	f := newFixture(t, func(o *script.Options) { o.Modules = testModules(t) })
	f.imports = []string{"arbor:crypto"}
	s := moduleStatus(t, f, requireBundle(`
		const { randomUUID } = mods['arbor:crypto'];
		return { a: randomUUID(), b: randomUUID() };
	`, "arbor:crypto"))
	assert.Equal(t, "id-1", s["a"])
	assert.Equal(t, "id-2", s["b"])
}
