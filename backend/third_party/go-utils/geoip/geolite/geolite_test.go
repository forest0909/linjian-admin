package geolite

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 仓库里的数据库文件，相对本包目录。
const testDBPath = "../../../../app/admin/service/data/geoip/GeoLite2-City.mmdb"

func TestGeoLite(t *testing.T) {
	g, err := NewClient(testDBPath)
	require.NoError(t, err)
	defer g.Close()

	ret, err := g.Query("47.108.149.89")
	assert.Nil(t, err)
	assert.Equal(t, "中国", ret.Country)
	assert.Equal(t, "四川", ret.Province)
	assert.Equal(t, "成都", ret.City)

	ret, err = g.Query("::1")
	assert.Nil(t, err)

	ret, err = g.Query("127.0.0.1")
	assert.Nil(t, err)
}

func TestNewClientMissingFile(t *testing.T) {
	g, err := NewClient(filepath.Join(t.TempDir(), "missing.mmdb"))
	assert.Error(t, err)
	assert.Nil(t, g)
}
