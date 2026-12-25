package svc

import (
	"testing"

	cs3User "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
)

func TestGuestMailToIdentityDisplayName(t *testing.T) {
	for id, want := range map[string]string{
		"x@xn--mller-kva.de":   "x@müller.de",
		"x@example.com":        "x@example.com",
		"x@xn--invalid-!!.com": "x@xn--invalid-!!.com",
	} {
		got, err := guestMailToIdentity(&cs3User.UserId{OpaqueId: id, Type: cs3User.UserType_USER_TYPE_GUEST})
		if err != nil {
			t.Fatal(err)
		}
		if got.DisplayName != want {
			t.Errorf("display name of %q: got %q, want %q", id, got.DisplayName, want)
		}
		if got.GetId() != id {
			t.Errorf("id of %q changed to %q", id, got.GetId())
		}
	}
}
