package handler

import (
	"haruki-cloud/internal/pjsk/requestbuilder"
)

// mergeParams aliases requestbuilder.MergeParams so all bridge call sites can
// keep using the short local name while sharing one implementation.
var mergeParams = requestbuilder.MergeParams
