package winelev

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestDispatchLocalAllowlistAndPayload(t *testing.T) {
	t.Parallel()
	const opName = "test.echo_op"
	RegisterHandler(opName, func(_ context.Context, payload json.RawMessage) (json.RawMessage, bool, error) {
		return payload, true, nil
	})

	resp := DispatchLocal(context.Background(), Request{
		Op:      opName,
		Payload: json.RawMessage(`{"ok":1}`),
	})
	if !resp.OK || !resp.RebootRequired || string(resp.Payload) != `{"ok":1}` {
		t.Fatalf("unexpected DispatchLocal response: %+v", resp)
	}

	unknown := DispatchLocal(context.Background(), Request{Op: "test.unregistered_op_xyz"})
	if unknown.OK || unknown.ExitCode == 0 {
		t.Fatalf("unregistered operation must be rejected: %+v", unknown)
	}

	if _, err := Execute(context.Background(), Request{Op: "test.unregistered_op_xyz"}); !errors.Is(err, ErrUnknownOperation) {
		t.Fatalf("Execute must reject unregistered op with ErrUnknownOperation, got: %v", err)
	}
}

func TestHandleInternalIgnoresNormalArgs(t *testing.T) {
	t.Parallel()
	if handled, code := HandleInternal([]string{"--demo"}); handled || code != 0 {
		t.Fatalf("HandleInternal should ignore non-elevated args: handled=%v code=%d", handled, code)
	}
	if handled, code := HandleInternal([]string{InternalFlag, "bad"}); !handled || code != 1 {
		// On non-windows HandleInternal returns (false, 0); on windows it rejects malformed args with (true, 1).
		if handled && code == 0 {
			t.Fatalf("malformed elevated args must not succeed")
		}
	}
	if handled, code := HandleInternal([]string{InternalFlag + "=bogus"}); handled && code == 0 {
		t.Fatalf("malformed equals-style elevated flag must not succeed")
	}
}
