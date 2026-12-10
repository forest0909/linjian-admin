package auth

import (
	"context"
	"reflect"
	"regexp"
	"strings"

	"github.com/go-kratos/kratos/v2/transport"
	"github.com/go-kratos/kratos/v2/transport/http"

	"go-wind-admin/third_party/go-utils/trans"
	authzEngine "go-wind-admin/third_party/kratos-authz/engine"
	authz "go-wind-admin/third_party/kratos-authz/middleware"

	authenticationV1 "go-wind-admin/api/gen/go/authentication/service/v1"
)

var pathParamRe = regexp.MustCompile(`\{([^}/]+)\}`)

// openAPIPathTemplate 把路由模板里的下划线路径参数（{user_id}）转成驼峰（{userId}）。
// 接口表来自 OpenAPI，OpenAPI 的路径参数是驼峰，不转的话多词参数的接口匹配不上策略。
func openAPIPathTemplate(tpl string) string {
	return pathParamRe.ReplaceAllStringFunc(tpl, func(m string) string {
		parts := strings.Split(m[1:len(m)-1], "_")
		for i := 1; i < len(parts); i++ {
			if parts[i] != "" {
				parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
			}
		}
		return "{" + strings.Join(parts, "") + "}"
	})
}

func processAuthz(
	ctx context.Context,
	tr transport.Transporter,
	tokenPayload *authenticationV1.UserTokenPayload,
) (context.Context, error) {
	path := authzEngine.Resource(tr.Operation())
	action := defaultAction

	var htr *http.Transport
	var ok bool
	if htr, ok = tr.(*http.Transport); ok {
		path = authzEngine.Resource(openAPIPathTemplate(htr.PathTemplate()))
		action = authzEngine.Action(htr.Request().Method)
	}

	//log.Infof("Coming API Request: PATH[%s] ACTION[%s] USER ROLES[%v] USER ID[%d]",
	//	path, action, tokenPayload.GetRoles(), tokenPayload.UserId,
	//)

	authzClaims := authzEngine.AuthClaims{
		Subjects: trans.Ptr(tokenPayload.GetRoles()),
		Action:   trans.Ptr(action),
		Resource: trans.Ptr(path),
	}

	ctx = authz.NewContext(ctx, &authzClaims)

	return ctx, nil
}

func setRequestOperationId(req interface{}, payload *authenticationV1.UserTokenPayload) error {
	if req == nil {
		return ErrInvalidRequest
	}

	v := reflect.ValueOf(req).Elem()
	field := v.FieldByName("OperatorId")
	if field.IsValid() && field.Kind() == reflect.Pointer {
		field.Set(reflect.ValueOf(&payload.UserId))
	}

	return nil
}
