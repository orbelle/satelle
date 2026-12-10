package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/localchain"
	"github.com/bobmcallan/satelle/internal/mirror"
	"github.com/bobmcallan/satelle/internal/readmodel"
	"github.com/bobmcallan/satelle/internal/web"
)

func satelledServer(t *testing.T, ms *mirror.Store, wrap func(http.Handler) http.Handler) *httptest.Server {
	t.Helper()
	webSrv := web.NewMirrorWithInstance(ms, config.CurrentInstanceID())
	g := readmodel.NewGRPCServer(&readmodel.Service{Store: ms})
	localchain.Register(g, &localchain.Service{Store: ms, OnChange: webSrv.Publish})
	handler := localchain.Dispatch(g, webSrv.Handler)
	if wrap != nil {
		handler = wrap(handler)
	}
	srv := httptest.NewUnstartedServer(handler)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	t.Cleanup(g.Stop)
	return srv
}
