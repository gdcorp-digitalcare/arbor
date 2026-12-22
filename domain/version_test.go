package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsValidVersion(t *testing.T) {
	for _, v := range []string{"0.1.0", "1.2.3", "10.0.0", "0.1.0-dev.17", "1.0.0-rc.1", "2.0.0-alpha"} {
		assert.True(t, IsValidVersion(v), v)
	}
	for _, v := range []string{"", "v1.2.3", "1", "1.2", "1.2.3+build.5", "01.2.3", "1.2.x", " 1.2.3", "latest"} {
		assert.False(t, IsValidVersion(v), v)
	}
	assert.NoError(t, ParseVersion("1.2.3"))
	err := ParseVersion("v1")
	assert.True(t, HasCode(err, "req.invalid.params"), "%v", err)
}

func TestCompareVersions(t *testing.T) {
	assert.Equal(t, -1, CompareVersions("1.2.0", "1.10.0"), "numeric, not lexical")
	assert.Equal(t, 1, CompareVersions("2.0.0", "1.99.99"))
	assert.Equal(t, 0, CompareVersions("1.2.3", "1.2.3"))
	assert.Equal(t, -1, CompareVersions("0.1.0-dev.9", "0.1.0-dev.10"), "dev builds count numerically")
	assert.Equal(t, -1, CompareVersions("0.1.0-dev.17", "0.1.0"), "a prerelease sorts before its release")
}

func TestVersionLine(t *testing.T) {
	assert.Equal(t, 1, VersionMajor("1.4.2"))
	assert.Equal(t, 4, VersionMinor("1.4.2"))
	assert.Equal(t, 0, VersionMajor("0.3.0-dev.2"))
	assert.Equal(t, 3, VersionMinor("0.3.0-dev.2"))

	assert.True(t, SameVersionLine("1.0.0", "1.9.3"), "1.x is one line")
	assert.False(t, SameVersionLine("1.0.0", "2.0.0"))
	assert.True(t, SameVersionLine("0.2.0", "0.2.7"), "below 1.0 the minor is the line")
	assert.False(t, SameVersionLine("0.2.0", "0.3.0"))

	assert.Equal(t, "2.0.0", NextVersionLine("1.4.2"))
	assert.Equal(t, "0.4.0", NextVersionLine("0.3.9"))
}

func TestDevVersion(t *testing.T) {
	assert.Equal(t, "0.1.0-dev.17", DevVersion("0.1.0", 17))
	base, n, ok := IsDevVersion("0.1.0-dev.17")
	require.True(t, ok)
	assert.Equal(t, "0.1.0", base)
	assert.Equal(t, 17, n)
	for _, v := range []string{"0.1.0", "0.1.0-rc.1", "0.1.0-dev", "0.1.0-dev.x", "0.1.0-dev.1.2", "0.1.0-dev.0", "0.1.0-dev.01", "x-dev.1", "1.0.0-rc.1-dev.2"} {
		_, _, ok := IsDevVersion(v)
		assert.False(t, ok, v)
	}
	assert.True(t, IsValidVersion(DevVersion("1.2.3", 1)))
}
