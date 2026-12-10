package geolite

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/oschwald/geoip2-golang"

	"go-wind-admin/third_party/go-utils/geoip"
)

const defaultOutputLanguage = "zh-CN"

// Client 地理位置解析结构体
type Client struct {
	db             *geoip2.Reader
	outputLanguage string
}

// NewClient 从 dbPath 读入 GeoLite2-City.mmdb。
//
// 整个文件读进内存，不用 geoip2.Open 的 mmap：mmap 下运维用 cp 原地覆盖文件时会先截断，
// 正在运行的进程下一次查询就会收到 SIGBUS 退出。读进内存后，换文件要重启进程才生效。
// 只接受城市库：放错成 ASN、Country 等其他库时在这里报错，不留到每次查询才失败。
func NewClient(dbPath string) (*Client, error) {
	data, err := os.ReadFile(dbPath)
	if err != nil {
		return nil, err
	}
	db, err := geoip2.FromBytes(data)
	if err != nil {
		return nil, err
	}
	if dbType := db.Metadata().DatabaseType; !strings.Contains(dbType, "City") {
		return nil, fmt.Errorf("geoip database type %q is not a City database", dbType)
	}
	return &Client{db: db, outputLanguage: defaultOutputLanguage}, nil
}

// Close 关闭客户端
func (g *Client) Close() error {
	if g.db == nil {
		return nil
	}
	return g.db.Close()
}

// SetLanguage 设置输出的语言，默认为：zh-CN
func (g *Client) SetLanguage(code string) {
	g.outputLanguage = code
}

// query 查询城市级别数据
func (g *Client) query(ip net.IP) (city *geoip2.City, err error) {
	return g.db.City(ip)
}

// Query 通过IP获取地区
func (g *Client) Query(rawIP string) (ret geoip.Result, err error) {
	ip := net.ParseIP(rawIP)
	if ip == nil {
		return ret, errors.New("invalid ip address")
	}

	isPrivate := IsPrivateIP(ip)
	if isPrivate {
		ret.Country = "局域网"
		ret.Province = "局域网"
		ret.City = "局域网"
		return ret, nil
	}

	record, err := g.query(ip)
	if err != nil {
		return ret, err
	}

	ret.Country = record.Country.Names[g.outputLanguage]
	if len(record.Subdivisions) > 0 {
		ret.Province = record.Subdivisions[0].Names[g.outputLanguage]
	}
	ret.City = record.City.Names[g.outputLanguage]

	return
}
