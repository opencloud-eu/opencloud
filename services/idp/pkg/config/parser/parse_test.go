package parser

import (
	"testing"

	"github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/services/idp/pkg/config"
	"github.com/opencloud-eu/opencloud/services/idp/pkg/config/defaults"
)

func TestValidateAuthorities(t *testing.T) {
	complete := config.Authority{ID: "pocket-id", Iss: "https://id.example.com", ClientID: "opencloud"}

	tests := []struct {
		name    string
		change  func(*config.Authority)
		wantErr string
	}{
		{"complete", func(*config.Authority) {}, ""},
		{"with more scopes", func(a *config.Authority) { a.Scopes = []string{"openid", "email"} }, ""},
		{"without id", func(a *config.Authority) { a.ID = "" }, "without id"},
		{"with a used id", func(a *config.Authority) { a.ID = "keycloak" }, "more than one authority"},
		{"without iss", func(a *config.Authority) { a.Iss = "" }, "https"},
		{"with an insecure iss", func(a *config.Authority) { a.Iss = "http://id.example.com" }, "https"},
		{"without client_id", func(a *config.Authority) { a.ClientID = "" }, "without client_id"},
		{"without the openid scope", func(a *config.Authority) { a.Scopes = []string{"profile"} }, "openid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := gomega.NewWithT(t)
			cfg := defaults.FullDefaultConfig()
			cfg.Ldap.BindPassword = "secret"
			authority := complete
			tt.change(&authority)
			cfg.Authorities = []config.Authority{
				{ID: "keycloak", Iss: "https://keycloak.example.com", ClientID: "opencloud"},
				authority,
			}

			err := Validate(cfg)

			if tt.wantErr == "" {
				g.Expect(err).ToNot(gomega.HaveOccurred())
				return
			}
			g.Expect(err).To(gomega.MatchError(gomega.ContainSubstring(tt.wantErr)))
		})
	}
}
