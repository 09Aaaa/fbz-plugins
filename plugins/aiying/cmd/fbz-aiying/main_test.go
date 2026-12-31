package main

import (
	"context"
	"testing"
)

func TestServeFailClosedWithoutSecrets(t *testing.T) {
	t.Setenv("FBZ_PLUGIN_BIND", "127.0.0.1:0")
	t.Setenv("FBZ_PLUGIN_DATA_DIR", t.TempDir())
	t.Setenv("FBZ_PLUGIN_SECRET", "")
	t.Setenv("PLUGIN_SECRET_KEY", "")
	t.Setenv("FBZ_ALLOW_INSECURE_LOCAL_NO_AUTH", "")

	if err := serve(context.Background()); err == nil {
		t.Fatal("expected serve() to fail closed when both secrets are empty")
	}
}
