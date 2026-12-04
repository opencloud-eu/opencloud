@ocm
Feature: Signed notification discovery
  As a federated peer
  I want to discover the notifications endpoint and public signing key

  Scenario Outline: An HTTPS peer advertises notifications and publishes an Ed25519 public key
    Given using server "<server>"
    When a user requests "/.well-known/ocm" with "GET" and no authentication
    Then the HTTP status code should be "200"
    And the JSON data of the response should match
      """
      {
        "type": "object",
        "required": ["enabled", "endPoint", "capabilities", "jwksUri"],
        "properties": {
          "enabled": {"const": true},
          "endPoint": {"const": "%base_url%/ocm"},
          "capabilities": {
            "type": "array",
            "minItems": 5,
            "maxItems": 5,
            "uniqueItems": true,
            "items": {
              "enum": ["invites", "webdav-uri", "protocol-object", "invite-wayf", "notifications"]
            }
          },
          "jwksUri": {"const": "%base_url%/.well-known/jwks.json"}
        }
      }
      """
    When a user requests "/.well-known/jwks.json" with "GET" and no authentication
    Then the HTTP status code should be "200"
    And the JSON data of the response should match
      """
      {
        "type": "object",
        "required": ["keys"],
        "properties": {
          "keys": {
            "type": "array",
            "minItems": 1,
            "maxItems": 1,
            "items": {
              "type": "object",
              "required": ["kty", "crv", "alg", "kid", "x"],
              "not": {"required": ["d"]},
              "properties": {
                "kty": {"const": "OKP"},
                "crv": {"const": "Ed25519"},
                "alg": {"const": "Ed25519"},
                "kid": {"type": "string", "minLength": 1},
                "x": {"type": "string", "pattern": "^[A-Za-z0-9_-]{43}$"}
              }
            }
          }
        }
      }
      """

    Examples:
      | server |
      | LOCAL  |
      | REMOTE |
