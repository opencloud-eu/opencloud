Feature: use auth-app token
  As a user
  I want to access my files with an auth-app token
  So that 3rd party apps can work with my files

  @env-config
  Scenario: user who has never logged in creates a folder with an auth-app token
    Given the config "AUTH_APP_ENABLE_IMPERSONATION" has been set to "true"
    And these users have been created without being initialized:
      | username |
      | Alice    |
    And the administrator has created app token for user "Alice" with expiration time "72h" using the auth-app API
    When user "Alice" creates folder "/created-with-app-token" using the last created app token
    Then the HTTP status code should be "201"
    And as "Alice" folder "/created-with-app-token" should exist
