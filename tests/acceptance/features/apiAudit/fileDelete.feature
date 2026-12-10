Feature: audit log of deleted files and folders
  As an administrator
  I want every deletion, and every refused deletion, to be recorded in the audit log
  So that I can find out who deleted which file or folder, and who tried to

  Background:
    Given these users have been created with default attributes:
      | username |
      | Alice    |
      | Brian    |
    And using spaces DAV path
    And using SharingNG


  Scenario: deleting a file and a folder in the personal space is recorded
    Given user "Alice" has created folder "auditFolder"
    And user "Alice" has uploaded file with content "audit" to "/audit.txt"
    When user "Alice" deletes file "/audit.txt" using the WebDAV API
    And user "Alice" deletes folder "/auditFolder" using the WebDAV API
    Then there should be an audit record "file.delete" with these fields:
      | field       | value       |
      | outcome     | success     |
      | actor.type  | user        |
      | actor.id    | Alice       |
      | target.type | file        |
      | target.name | audit.txt   |
      | target.path | ./audit.txt |
    And there should be an audit record "folder.delete" with these fields:
      | field       | value         |
      | outcome     | success       |
      | actor.id    | Alice         |
      | target.type | folder        |
      | target.name | auditFolder   |
      | target.path | ./auditFolder |


  Scenario Outline: deleting a file or a folder in a share with the Editor role is recorded
    Given user "Alice" has created folder "folderToShare"
    And user "Alice" has created folder "folderToShare/subFolder"
    And user "Alice" has uploaded file with content "audit" to "/folderToShare/audit.txt"
    And user "Alice" has sent the following resource share invitation:
      | resource        | folderToShare |
      | space           | Personal      |
      | sharee          | Brian         |
      | shareType       | user          |
      | permissionsRole | Editor        |
    When user "Brian" removes the <resource-type> "folderToShare/<resource>" from space "Shares"
    Then the HTTP status code should be "204"
    And there should be an audit record "<event>" with these fields:
      | field       | value                      |
      | outcome     | success                    |
      | actor.id    | Brian                      |
      | target.type | <resource-type>            |
      | target.name | <resource>                 |
      | target.path | ./folderToShare/<resource> |
    Examples:
      | resource-type | resource  | event         |
      | file          | audit.txt | file.delete   |
      | folder        | subFolder | folder.delete |


  Scenario Outline: a refused deletion in a share with the Viewer role is recorded
    Given user "Alice" has created folder "folderToShare"
    And user "Alice" has created folder "folderToShare/subFolder"
    And user "Alice" has uploaded file with content "audit" to "/folderToShare/audit.txt"
    And user "Alice" has sent the following resource share invitation:
      | resource        | folderToShare |
      | space           | Personal      |
      | sharee          | Brian         |
      | shareType       | user          |
      | permissionsRole | Viewer        |
    When user "Brian" removes the <resource-type> "folderToShare/<resource>" from space "Shares"
    Then the HTTP status code should be "403"
    And there should be an audit record "<event>" with these fields:
      | field          | value             |
      | outcome        | denied            |
      | outcome.reason | permission_denied |
      | actor.id       | Brian             |
      | target.type    | <resource-type>   |
      | target.name    | <resource>        |
    And there should be "0" audit records "<event>" with these fields:
      | field    | value   |
      | outcome  | success |
      | actor.id | Brian   |
    Examples:
      | resource-type | resource  | event         |
      | file          | audit.txt | file.delete   |
      | folder        | subFolder | folder.delete |


  Scenario: deleting a file in a project space as Space Editor is recorded
    Given the administrator has assigned the role "Space Admin" to user "Alice" using the Graph API
    And user "Alice" has created a space "projectSpace" with the default quota using the Graph API
    And user "Alice" has uploaded a file inside space "projectSpace" with content "audit" to "audit.txt"
    And user "Alice" has sent the following space share invitation:
      | space           | projectSpace |
      | sharee          | Brian        |
      | shareType       | user         |
      | permissionsRole | Space Editor |
    When user "Brian" removes the file "audit.txt" from space "projectSpace"
    Then the HTTP status code should be "204"
    And there should be an audit record "file.delete" with these fields:
      | field       | value       |
      | outcome     | success     |
      | actor.id    | Brian       |
      | target.type | file        |
      | target.name | audit.txt   |
      | target.path | ./audit.txt |


  Scenario: a refused deletion in a project space as Space Viewer is recorded
    Given the administrator has assigned the role "Space Admin" to user "Alice" using the Graph API
    And user "Alice" has created a space "projectSpace" with the default quota using the Graph API
    And user "Alice" has uploaded a file inside space "projectSpace" with content "audit" to "audit.txt"
    And user "Alice" has sent the following space share invitation:
      | space           | projectSpace |
      | sharee          | Brian        |
      | shareType       | user         |
      | permissionsRole | Space Viewer |
    When user "Brian" removes the file "audit.txt" from space "projectSpace"
    Then the HTTP status code should be "403"
    And there should be an audit record "file.delete" with these fields:
      | field          | value             |
      | outcome        | denied            |
      | outcome.reason | permission_denied |
      | actor.id       | Brian             |
      | target.type    | file              |
      | target.name    | audit.txt         |


  Scenario: deleting a file through a public link with the edit role is recorded
    Given user "Alice" has created folder "linkFolder"
    And user "Alice" has uploaded file with content "audit" to "/linkFolder/audit.txt"
    And user "Alice" has created the following resource link share:
      | resource        | linkFolder |
      | space           | Personal   |
      | permissionsRole | edit       |
      | password        | %public%   |
    When the public deletes file "audit.txt" from the last link share with password "%public%" using the public WebDAV API
    Then the HTTP status code should be "204"
    And there should be an audit record "file.delete" with these fields:
      | field       | value                  |
      | outcome     | success                |
      | actor.type  | public_link            |
      | target.type | file                   |
      | target.name | audit.txt              |
      | target.path | ./linkFolder/audit.txt |

  @issue-4295
  Scenario: a refused deletion through a public link with the view role is recorded
    Given user "Alice" has created folder "linkFolder"
    And user "Alice" has uploaded file with content "audit" to "/linkFolder/audit.txt"
    And user "Alice" has created the following resource link share:
      | resource        | linkFolder |
      | space           | Personal   |
      | permissionsRole | view       |
      | password        | %public%   |
    When the public deletes file "audit.txt" from the last link share with password "%public%" using the public WebDAV API
    Then the HTTP status code should be "403"
    And there should be an audit record "file.delete" with these fields:
      | field          | value             |
      | outcome        | denied            |
      | outcome.reason | permission_denied |
      | actor.type     | public_link       |
      | target.type    | file              |
      | target.name    | audit.txt         |
