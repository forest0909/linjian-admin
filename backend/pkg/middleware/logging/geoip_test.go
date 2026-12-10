package logging

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 仓库里的 GeoIP 数据库，相对本包目录。本包其他用例（公网 IP 解析成「美国」等）都靠它。
const testGeoIPDBPath = "../../../app/admin/service/data/geoip/GeoLite2-City.mmdb"

func TestMain(m *testing.M) {
	if err := os.Setenv("GEOIP_DB_PATH", testGeoIPDBPath); err != nil {
		fmt.Fprintln(os.Stderr, "set GEOIP_DB_PATH:", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// resetIPClient 让下一次 getIPClient 按当前环境变量重新加载，用例结束后再重置回去。
func resetIPClient(t *testing.T) {
	t.Helper()
	reset := func() {
		if ipClient != nil {
			if err := ipClient.Close(); err != nil {
				t.Errorf("close geoip client: %v", err)
			}
		}
		ipClient = nil
		ipClientOnce = sync.Once{}
	}
	reset()
	t.Cleanup(reset)
}

type countingLogger struct {
	mu    sync.Mutex
	warns []string
}

func (l *countingLogger) Log(level log.Level, keyvals ...any) error {
	if level == log.LevelWarn {
		l.mu.Lock()
		l.warns = append(l.warns, fmt.Sprint(keyvals...))
		l.mu.Unlock()
	}
	return nil
}

// TestGeoIPFilePresent 数据库文件在：公网 IP 解析出归属地。
func TestGeoIPFilePresent(t *testing.T) {
	resetIPClient(t)

	info := fillGeoLocation("47.108.149.89")
	assert.Equal(t, "中国", info.GetCountryCode())
	assert.Equal(t, "四川", info.GetProvince())
	assert.Equal(t, "成都", info.GetCity())
}

// TestGeoIPFileMissing 数据库文件缺失：不 panic，归属地全空，只告警一次且带路径。
func TestGeoIPFileMissing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "GeoLite2-City.mmdb")
	t.Setenv("GEOIP_DB_PATH", missing)
	resetIPClient(t)

	logger := &countingLogger{}
	prev := log.GetLogger()
	log.SetLogger(logger)
	t.Cleanup(func() { log.SetLogger(prev) })

	for _, ip := range []string{"47.108.149.89", "8.8.8.8", "127.0.0.1"} {
		info := fillGeoLocation(ip)
		require.NotNil(t, info)
		assert.Empty(t, info.GetCountryCode(), ip)
		assert.Empty(t, info.GetProvince(), ip)
		assert.Empty(t, info.GetCity(), ip)
	}

	require.Len(t, logger.warns, 1, "缺文件只告警一次")
	assert.Contains(t, logger.warns[0], missing)
}
