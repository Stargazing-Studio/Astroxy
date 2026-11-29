package api

import (
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/sub"
	"net/http"
)

func outputNames(w http.ResponseWriter, r *http.Request, nodes []model.Proxy) ([]model.Proxy, bool) {
	out, err := sub.NamedNodes(nodes, r.URL.Query().Get("name_template"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return nil, false
	}
	return out, true
}
