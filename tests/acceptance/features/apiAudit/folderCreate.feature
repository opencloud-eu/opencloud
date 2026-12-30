Feature: audit log of created folders
  As an administrator
  I want every created folder, and every refused attempt, to be recorded in the audit log
  So that I can find out who created which folder, and who tried to

  Background:
    Given these users have been created with default attributes:
      | username |
      | Alice    |
      | Brian    |
    And using spaces DAV path
    And using SharingNG


  Scenario: creating a folder in the personal space is recorded
    When user "Alice" creates folder "/auditFolder" using the WebDAV API
    Then the HTTP status code should be "201"
    And there should be an audit record "folder.create" with these fields:
      | field       | value         |
      | outcome     | success       |
      | actor.type  | user          |
      | actor.id    | Alice         |
      | target.type | folder        |
      | target.name | auditFolder   |
      | target.path | ./auditFolder |


  Scenario: creating a folder in a share with the Editor role is recorded
    Given user "Alice" has created folder "folderToShare"
    And user "Alice" has sent the following resource share invitation:
      | resource        | folderToShare |
      | space           | Personal      |
      | sharee          | Brian         |
      | shareType       | user          |
      | permissionsRole | Editor        |
    When user "Brian" creates a folder "folderToShare/auditFolder" in space "Shares" using the WebDav Api
    Then the HTTP status code should be "201"
    And there should be an audit record "folder.create" with these fields:
      | field       | value                       |
      | outcome     | success                     |
      | actor.id    | Brian                       |
      | target.type | folder                      |
      | target.name | auditFolder                 |
      | target.path | ./folderToShare/auditFolder |


  Scenario: a refused folder creation in a share with the Viewer role is recorded
    Given user "Alice" has created folder "folderToShare"
    And user "Alice" has sent the following resource share invitation:
      | resource        | folderToShare |
      | space           | Personal      |
      | sharee          | Brian         |
      | shareType       | user          |
      | permissionsRole | Viewer        |
    When user "Brian" creates a folder "folderToShare/auditFolder" in space "Shares" using the WebDav Api
    Then the HTTP status code should be "403"
    And there should be an audit record "folder.create" with these fields:
      | field          | value             |
      | outcome        | denied            |
      | outcome.reason | permission_denied |
      | actor.id       | Brian             |
      | target.type    | folder            |
      | target.name    | auditFolder       |
    And there should be "0" audit records "folder.create" with these fields:
      | field    | value   |
      | outcome  | success |
      | actor.id | Brian   |
