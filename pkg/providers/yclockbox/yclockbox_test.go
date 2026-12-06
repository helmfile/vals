package yclockbox

import (
	"context"
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/yandex-cloud/go-genproto/yandex/cloud/lockbox/v1"
	lockboxsdk "github.com/yandex-cloud/go-sdk/services/lockbox/v1"
	"google.golang.org/grpc"

	"github.com/helmfile/vals/pkg/log"
)

// fakePayloadClient records the last Get request it received and answers it
// with a canned payload or error. The provider only ever calls Get, so the
// remaining methods of the embedded interface are deliberately left unimplemented.
type fakePayloadClient struct {
	lockboxsdk.PayloadClient

	got  *lockbox.GetPayloadRequest
	resp *lockbox.Payload
	err  error
}

func (f *fakePayloadClient) Get(_ context.Context, req *lockbox.GetPayloadRequest, _ ...grpc.CallOption) (*lockbox.Payload, error) {
	f.got = req
	return f.resp, f.err
}

func newTestProvider(client lockboxsdk.PayloadClient, versionId string) *provider {
	return &provider{
		logger:        log.New(log.Config{Output: io.Discard}),
		payloadClient: client,
		versionId:     versionId,
	}
}

func TestGetStringMap(t *testing.T) {
	const secretId = "e6qeoqvd88dcpf044n5i"

	tests := []struct {
		payload   *lockbox.Payload
		want      map[string]any
		name      string
		versionId string
	}{
		{
			name:      "text and binary entries",
			versionId: "e6qn22seoaprg9cbe1dj",
			payload: &lockbox.Payload{Entries: []*lockbox.Payload_Entry{
				{Key: "text", Value: &lockbox.Payload_Entry_TextValue{TextValue: "value"}},
				{Key: "binary", Value: &lockbox.Payload_Entry_BinaryValue{BinaryValue: []byte{0x00, 0xff}}},
				{Key: "empty", Value: &lockbox.Payload_Entry_TextValue{TextValue: ""}},
			}},
			want: map[string]any{"text": "value", "binary": "\x00\xff", "empty": ""},
		},
		{
			name:    "no entries",
			payload: &lockbox.Payload{},
			want:    map[string]any{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakePayloadClient{resp: tt.payload}
			p := newTestProvider(client, tt.versionId)

			got, err := p.GetStringMap(secretId)
			if err != nil {
				t.Fatalf("GetStringMap: unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("GetStringMap = %#v, want %#v", got, tt.want)
			}
			if client.got.GetSecretId() != secretId || client.got.GetVersionId() != tt.versionId {
				t.Errorf("Get request = secret %q, version %q; want secret %q, version %q",
					client.got.GetSecretId(), client.got.GetVersionId(), secretId, tt.versionId)
			}
		})
	}
}

func TestGetStringMapError(t *testing.T) {
	wantErr := errors.New("payload: permission denied")
	p := newTestProvider(&fakePayloadClient{err: wantErr}, "")

	got, err := p.GetStringMap("secret-id")
	if !errors.Is(err, wantErr) {
		t.Fatalf("GetStringMap error = %v, want %v", err, wantErr)
	}
	if got != nil {
		t.Errorf("GetStringMap = %#v, want nil", got)
	}
}

func TestGetString(t *testing.T) {
	p := newTestProvider(&fakePayloadClient{resp: &lockbox.Payload{Entries: []*lockbox.Payload_Entry{
		{Key: "key", Value: &lockbox.Payload_Entry_TextValue{TextValue: "value"}},
	}}}, "")

	got, err := p.GetString("secret-id")
	if err != nil {
		t.Fatalf("GetString: unexpected error: %v", err)
	}
	if want := `{"key":"value"}`; got != want {
		t.Errorf("GetString = %q, want %q", got, want)
	}
}

func TestGetStringError(t *testing.T) {
	wantErr := errors.New("payload: permission denied")
	p := newTestProvider(&fakePayloadClient{err: wantErr}, "")

	got, err := p.GetString("secret-id")
	if !errors.Is(err, wantErr) {
		t.Fatalf("GetString error = %v, want %v", err, wantErr)
	}
	if got != "" {
		t.Errorf("GetString = %q, want empty string", got)
	}
}

func TestNilProvider(t *testing.T) {
	var p *provider

	if got, err := p.GetString("secret-id"); err == nil || got != "" {
		t.Errorf("nil provider GetString = (%q, %v), want (\"\", error)", got, err)
	}
	if got, err := p.GetStringMap("secret-id"); err == nil || got != nil {
		t.Errorf("nil provider GetStringMap = (%#v, %v), want (nil, error)", got, err)
	}
}
