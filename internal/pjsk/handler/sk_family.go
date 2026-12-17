package handler

import (
	"errors"
	"strings"

	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/render/sk"
	"haruki-cloud/utils/usererror"
)

// skDeps are the dependencies of the SK (event ranking tracker) family.
type skDeps struct {
	// sk renders the tracker images; nil when the tracker controller is not
	// configured.
	sk *sk.Controller
}

// skFamily executes the SK commands. Binding, World Link character and SK
// layout resolution go through the request services (rc.svc()).
type skFamily struct {
	sk *sk.Controller
}

func newSKFamily(deps skDeps) *skFamily {
	return &skFamily{sk: deps.sk}
}

func (f *skFamily) executeSK(rc *RequestContext) (message onebot11.Message, err error) {
	defer func() {
		err = normalizeSKUserFacingError(err)
	}()

	if rc == nil || f == nil || f.sk == nil {
		return nil, usererror.Misconfigured(errors.New("sk service unavailable: tracker controller is not configured"))
	}
	skCtrl := f.sk.WithContext(rc.Ctx)
	result, err := executeSKMode(rc, skCtrl)
	if err != nil {
		return nil, err
	}
	message, err = rc.RenderedImageMessage(result.image)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(result.warning) != "" {
		return append(onebot11.Message{onebot11.Text(result.warning)}, message...), nil
	}
	return message, nil
}
