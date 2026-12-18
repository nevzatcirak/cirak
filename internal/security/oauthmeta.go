package security

import "encoding/json"

// ADR-039 section 4 (B), S0: the two metadata documents. They are built from the configured public origin only (no principal, no path, no secret), are public by design
// (RFC 9728 and RFC 8414) and are served only in both and oauth modes. DCR, CIMD, introspection, revocation and a JWKS are not advertised: none is built (DESIGN-QUESTION 2).

type protectedResource struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
}

type authorizationServer struct {
	Issuer                                 string   `json:"issuer"`
	AuthorizationEndpoint                  string   `json:"authorization_endpoint"`
	TokenEndpoint                          string   `json:"token_endpoint"`
	ResponseTypesSupported                 []string `json:"response_types_supported"`
	GrantTypesSupported                    []string `json:"grant_types_supported"`
	CodeChallengeMethodsSupported          []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported      []string `json:"token_endpoint_auth_methods_supported"`
	ScopesSupported                        []string `json:"scopes_supported"`
	AuthorizationResponseIssParamSupported bool     `json:"authorization_response_iss_parameter_supported"`
}

// ProtectedResourceMetadata is /.well-known/oauth-protected-resource (RFC 9728): the resource is the origin plus /mcp and the authorization server is the origin itself.
func ProtectedResourceMetadata(origin string) []byte {
	b, _ := json.Marshal(protectedResource{Resource: origin + PathMCP, AuthorizationServers: []string{origin}})
	return append(b, '\n')
}

// AuthorizationServerMetadata is /.well-known/oauth-authorization-server (RFC 8414). The client is confidential (DESIGN-QUESTION 6, D75), so a public client (none) is not
// offered; PKCE is S256 only; the authorization response carries iss (RFC 9207).
func AuthorizationServerMetadata(origin string) []byte {
	b, _ := json.Marshal(authorizationServer{
		Issuer:                                 origin,
		AuthorizationEndpoint:                  origin + PathAuthorize,
		TokenEndpoint:                          origin + PathToken,
		ResponseTypesSupported:                 []string{"code"},
		GrantTypesSupported:                    []string{"authorization_code", "refresh_token"},
		CodeChallengeMethodsSupported:          []string{"S256"},
		TokenEndpointAuthMethodsSupported:      []string{"client_secret_post", "client_secret_basic"},
		ScopesSupported:                        []string{"offline_access"},
		AuthorizationResponseIssParamSupported: true,
	})
	return append(b, '\n')
}
