package rpccommon

import (
	"net"
	"testing"
	"time"

	"github.com/go-delve/delve/service"
	"github.com/go-delve/delve/service/debugger"
	"github.com/go-delve/delve/service/rpc2"
)

func TestRebuildWithTrimpathRPC(t *testing.T) {
	for _, tc := range []struct {
		name      string
		legacy    bool
		wantError string
	}{
		{name: "current server", wantError: "cannot restart process Delve did not create"},
		{name: "legacy server", legacy: true, wantError: "unknown method: RPCServer.RebuildWithTrimpath"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A configured attach PID exercises the restart guard without attaching.
			config := &service.Config{APIVersion: 2, Debugger: debugger.Config{AttachPid: 1}}
			server := NewServer(config)
			methods := map[string]*methodType{}
			suitableMethods2(rpc2.NewServer(config, nil), methods)
			suitableMethodsCommon(&RPCServer{server}, methods)
			if tc.legacy {
				delete(methods, "RPCServer.RebuildWithTrimpath")
			}
			finishMethodsMapInit(methods)
			server.methodMaps = []map[string]*methodType{nil, methods}

			clientConn, serverConn := net.Pipe()
			defer clientConn.Close()
			if err := clientConn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			go server.serveJSONCodec(serverConn)

			client := rpc2.NewClientFromConn(clientConn)
			_, err := client.RebuildWithTrimpath()
			if err == nil || err.Error() != tc.wantError {
				t.Fatalf("RebuildWithTrimpath error = %v, want %q", err, tc.wantError)
			}
		})
	}
}
