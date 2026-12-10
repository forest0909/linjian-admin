package geolite

import (
	"bytes"
	"os"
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

// 打开之后文件被原地截断（cp 覆盖的第一步），已加载的客户端照常查询，进程不会崩。
func TestQueryAfterFileTruncated(t *testing.T) {
	data, err := os.ReadFile(testDBPath)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "GeoLite2-City.mmdb")
	require.NoError(t, os.WriteFile(path, data, 0o600))

	g, err := NewClient(path)
	require.NoError(t, err)
	defer g.Close()
	require.NoError(t, os.Truncate(path, 0))

	ret, err := g.Query("47.108.149.89")
	require.NoError(t, err)
	assert.Equal(t, "中国", ret.Country)
}

// 放错成非城市库时在加载阶段报错。
func TestNewClientRejectsNonCityDatabase(t *testing.T) {
	data, err := os.ReadFile(testDBPath)
	require.NoError(t, err)
	// 元数据在文件末尾，把最后一处库类型改成等长的另一种合法类型。
	i := bytes.LastIndex(data, []byte("GeoLite2-City"))
	require.Positive(t, i)
	copy(data[i:], "GeoIP2-Domain")
	path := filepath.Join(t.TempDir(), "other.mmdb")
	require.NoError(t, os.WriteFile(path, data, 0o600))

	g, err := NewClient(path)
	assert.ErrorContains(t, err, "not a City database")
	assert.Nil(t, g)
}
