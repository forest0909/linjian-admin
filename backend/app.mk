# Makefile for building the 林间 Admin service application

MKFILE_PATH := $(abspath $(lastword $(MAKEFILE_LIST)))
MKFILE_DIR  := $(dir $(MKFILE_PATH))
ENV_FILE    := $(MKFILE_DIR).env

# load environment variables from .env file if it exists
ifneq (,$(wildcard $(ENV_FILE)))
    include $(ENV_FILE)
    export
endif

GOPATH ?= $(shell go env GOPATH)
# GOVERSION is the current go version, e.g. go1.9.2
GOVERSION ?= $(shell go version | awk '{print $$3;}')

# Ensure GOPATH is set before running build process.
ifeq "$(GOPATH)" ""
  $(error Please set the environment variable GOPATH before running `make`)
endif
FAIL_ON_STDOUT	:= awk '{ print } END { if (NR > 0) { exit 1 } }'

GO_CMD			:= GO111MODULE=on go
GIT_CMD			:= git
DOCKER_CMD		:= docker

ARCH			:= "`uname -s`"
LINUX			:= "Linux"
MAC				:= "Darwin"

DEFAULT_VERSION	?= $(SERVICE_APP_VERSION)

ifeq ($(OS),Windows_NT)
    IS_WINDOWS	:= TRUE
endif

ifneq (git,)
	GIT_EXIST	:= TRUE
endif

ifneq ("$(wildcard .git)", "")
	HAS_DOTGIT	:= TRUE
endif

ifeq ($(GIT_EXIST),TRUE)
ifeq ($(HAS_DOTGIT),TRUE)
	# CUR_TAG is the last git tag plus the delta from the current commit to the tag
	# e.g. v1.5.5-<nr of commits since>-g<current git sha>
	CUR_TAG ?= $(shell git describe --tags --first-parent)

	# LAST_TAG is the last git tag
    # e.g. v1.5.5
    LAST_TAG ?= $(shell git describe --match "v*" --abbrev=0 --tags --first-parent)

    # VERSION is the last git tag without the 'v'
    # e.g. 1.5.5
    VERSION ?= $(shell git describe --match "v*" --abbrev=0 --tags --first-parent | cut -c 2-)
endif
endif

CUR_TAG		?= $(DEFAULT_VERSION)
LAST_TAG	?= v$(DEFAULT_VERSION)
VERSION		?= $(DEFAULT_VERSION)

# GOFLAGS is the flags for the go compiler.
LDFLAGS ?= -X main.version=$(VERSION)
GOFLAGS ?=

APP_RELATIVE_PATH	:= $(shell a=`basename $$PWD` && cd .. && b=`basename $$PWD` && echo $$b/$$a)
SERVICE_NAME		:= $(shell a=`basename $$PWD` && cd .. && b=`basename $$PWD` && echo $$b)
APP_NAME			:= $(shell echo $(APP_RELATIVE_PATH) | sed -En "s/\//-/p")

.PHONY: build clean docker gen ent api openapi run run-miniapp-mock app help

# show environment variables
env:
	echo "GOPATH: $(GOPATH)"
	echo "GOVERSION: $(GOVERSION)"
	echo "GOFLAGS: $(GOFLAGS)"
	echo "LDFLAGS: $(LDFLAGS)"
	echo "PROJECT_NAME: $(PROJECT_NAME)"
	echo "SERVICE_APP_VERSION: $(SERVICE_APP_VERSION)"
	echo "APP_RELATIVE_PATH: $(APP_RELATIVE_PATH)"
	echo "SERVICE_NAME: $(SERVICE_NAME)"
	echo "APP_NAME: $(APP_NAME)"
	echo "CUR_TAG: $(CUR_TAG)"
	echo "LAST_TAG: $(LAST_TAG)"
	echo "VERSION: $(VERSION)"

# 正式打包入口（build、build_only）拒绝 miniapp_mock 编译标签：带这个标签的制品里是微信登录的 mock 实现。
# 标签可能从三处进来：make 的 GOFLAGS 变量、环境变量 GOFLAGS、go env -w 写下的 GOFLAGS。
# 这里问 go 工具本身「这次构建实际生效的标签」，三处都覆盖。只在这两个目标的配方里展开，
# 开发用的 run-miniapp-mock 不受影响。
RELEASE_BUILD_TAGS = $(shell go list $(GOFLAGS) -f "{{context.BuildTags}}" ./cmd/server)
define reject_mock_tag
$(if $(findstring miniapp_mock,$(RELEASE_BUILD_TAGS)),$(error miniapp_mock build tag is active (check GOFLAGS); refusing to build a release artifact with the mock WeChat client))
endef

# 正式打包（build、build_only）：-trimpath 去掉本机路径，-s -w 去掉符号表和调试信息；
# run 目标不带，开发时保留符号。

# build golang application
build: api openapi
	$(reject_mock_tag)
	go build -trimpath $(GOFLAGS) -ldflags "-s -w $(LDFLAGS)" -o ./bin/ ./...

# build golang application only
build_only:
	$(reject_mock_tag)
	go build -trimpath $(GOFLAGS) -ldflags "-s -w $(LDFLAGS)" -o ./bin/ ./...

# run application
run: api openapi
	go run $(GOFLAGS) -ldflags "$(LDFLAGS)" ./cmd/server -c ./configs

# 本机开发：带 miniapp_mock 标签编译，微信小程序登录用 mock 客户端（不调微信）。
# mock_openid_<串> / mock_phone_<号码> 直接通过，只能连本机的开发库和开发 Redis。
# 正式制品（make build、Docker 镜像）不带这个标签，读到 mock 配置会拒绝启动。
run-miniapp-mock: api openapi
	GWA_WECHAT_MINIAPP_MOCK=true GWA_WECHAT_MINIAPP_APP_ID=$${GWA_WECHAT_MINIAPP_APP_ID:-wx-mock-appid} \
		go run -tags miniapp_mock $(GOFLAGS) -ldflags "$(LDFLAGS)" ./cmd/server -c ./configs

# build service app
app: api openapi ent build

# clean build files
clean:
	go clean
	$(if $(IS_WINDOWS), del "coverage.out", rm -f "coverage.out")

# generate code
gen: ent api openapi

# generate ent code, if ent schema exist in the project's internal/data/ent folder
ent:
ifneq ("$(wildcard ./internal/data/ent)","")
	ent generate \
				--feature privacy \
				--feature entql \
				--feature sql/modifier \
				--feature sql/upsert \
				--feature sql/lock \
				--feature sql/execquery \
				./internal/data/ent/schema
endif

# generate protobuf api go code
api:
	cd ../../../api && \
	buf generate && \
	buf generate --template buf.gen.conf.yaml

# generate protobuf api OpenAPI v3 docs
openapi:
	cd ../../../api && \
	buf generate --template buf.admin.openapi.gen.yaml

# build docker image
docker:
	docker build -t $(PROJECT_NAME)/$(APP_NAME) \
				  --build-arg SERVICE_NAME=$(SERVICE_NAME) \
				  --build-arg APP_VERSION=$(APP_VERSION) \
				  -f ../../../Dockerfile ../../../

# show help
help:
	echo ""
	echo "Usage:"
	echo " make [target]"
	echo ""
	echo "Targets:"
	awk '/^[a-zA-Z\-_0-9]+:/ { \
	helpMessage = match(lastLine, /^# (.*)/); \
		if (helpMessage) { \
			helpCommand = substr($$1, 0, index($$1, ":")-1); \
			helpMessage = substr(lastLine, RSTART + 2, RLENGTH); \
			printf "\033[36m%-22s\033[0m %s\n", helpCommand,helpMessage; \
		} \
	} \
	{ lastLine = $$0 }' $(MAKEFILE_LIST)

.DEFAULT_GOAL := help
