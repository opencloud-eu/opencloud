Feature: audit log of file uploads
  As an administrator
  I want every upload, and every refused upload, to be recorded in the audit log
  So that I can find out who changed which file, and who tried to

  Background:
    Given these users have been created with default attributes:
      | username |
      | Alice    |
      | Brian    |
    And using spaces DAV path
    And using SharingNG


  Scenario: uploading a file into a share with the Editor role is recorded
    Given user "Alice" has created folder "folderToShare"
    And user "Alice" has sent the following resource share invitation:
      | resource        | folderToShare |
      | space           | Personal      |
      | sharee          | Brian         |
      | shareType       | user          |
      | permissionsRole | Editor        |
    When user "Brian" uploads a file inside space "Shares" with content "audit" to "/folderToShare/audit.txt" using the WebDAV API
    Then the HTTP status code should be "201"
    And there should be an audit record "file.upload" with these fields:
      | field       | value                     |
      | outcome     | success                   |
      | actor.type  | user                      |
      | actor.id    | Brian                     |
      | target.type | file                      |
      | target.name | audit.txt                 |
      | target.path | ./folderToShare/audit.txt |

  @issue-4294
  Scenario Outline: a refused upload into a share with the Viewer role is recorded
    Given user "Alice" has created folder "folderToShare"
    And user "Alice" has uploaded file with content "audit" to "/folderToShare/existing.txt"
    And user "Alice" has sent the following resource share invitation:
      | resource        | folderToShare |
      | space           | Personal      |
      | sharee          | Brian         |
      | shareType       | user          |
      | permissionsRole | Viewer        |
    When user "Brian" uploads a file inside space "Shares" with content "changed" to "/folderToShare/<file-name>" using the WebDAV API
    Then the HTTP status code should be "403"
    And there should be an audit record "file.upload" with these fields:
      | field          | value             |
      | outcome        | denied            |
      | outcome.reason | permission_denied |
      | actor.id       | Brian             |
      | target.name    | <file-name>       |
    And there should be "0" audit records "file.upload" with these fields:
      | field    | value   |
      | outcome  | success |
      | actor.id | Brian   |
    Examples:
      | file-name    |
      | new.txt      |
      | existing.txt |

  @issue-4294
  Scenario: a refused TUS upload into a share with the Viewer role is recorded
    Given user "Alice" has created folder "folderToShare"
    And user "Alice" has sent the following resource share invitation:
      | resource        | folderToShare |
      | space           | Personal      |
      | sharee          | Brian         |
      | shareType       | user          |
      | permissionsRole | Viewer        |
    When user "Brian" uploads a file with content "audit" to "/folderToShare/audit.txt" via TUS inside of the space "Shares" using the WebDAV API
    Then there should be an audit record "file.upload" with these fields:
      | field          | value             |
      | outcome        | denied            |
      | outcome.reason | permission_denied |
      | actor.id       | Brian             |
      | target.name    | audit.txt         |
    And there should be "0" audit records "file.upload" with these fields:
      | field    | value   |
      | outcome  | success |
      | actor.id | Brian   |


  Scenario: uploading a file into a project space as Space Editor is recorded
    Given the administrator has assigned the role "Space Admin" to user "Alice" using the Graph API
    And user "Alice" has created a space "projectSpace" with the default quota using the Graph API
    And user "Alice" has sent the following space share invitation:
      | space           | projectSpace |
      | sharee          | Brian        |
      | shareType       | user         |
      | permissionsRole | Space Editor |
    When user "Brian" uploads a file inside space "projectSpace" with content "audit" to "audit.txt" using the WebDAV API
    Then the HTTP status code should be "201"
    And there should be an audit record "file.upload" with these fields:
      | field       | value       |
      | outcome     | success     |
      | actor.id    | Brian       |
      | target.type | file        |
      | target.name | audit.txt   |
      | target.path | ./audit.txt |

  @issue-4294
  Scenario: a refused upload into a project space as Space Viewer is recorded
    Given the administrator has assigned the role "Space Admin" to user "Alice" using the Graph API
    And user "Alice" has created a space "projectSpace" with the default quota using the Graph API
    And user "Alice" has sent the following space share invitation:
      | space           | projectSpace |
      | sharee          | Brian        |
      | shareType       | user         |
      | permissionsRole | Space Viewer |
    When user "Brian" uploads a file inside space "projectSpace" with content "audit" to "audit.txt" using the WebDAV API
    Then the HTTP status code should be "403"
    And there should be an audit record "file.upload" with these fields:
      | field          | value             |
      | outcome        | denied            |
      | outcome.reason | permission_denied |
      | actor.id       | Brian             |
      | target.name    | audit.txt         |


  Scenario: uploading a file through a public link with the edit role is recorded
    Given user "Alice" has created folder "linkFolder"
    And user "Alice" has created the following resource link share:
      | resource        | linkFolder |
      | space           | Personal   |
      | permissionsRole | edit       |
      | password        | %public%   |
    When the public uploads file "audit.txt" with password "%public%" and content "audit" using the public WebDAV API
    Then the HTTP status code should be "201"
    And there should be an audit record "file.upload" with these fields:
      | field       | value                  |
      | outcome     | success                |
      | actor.type  | public_link            |
      | target.type | file                   |
      | target.name | audit.txt              |
      | target.path | ./linkFolder/audit.txt |

  @issue-4294
  Scenario: a refused upload through a public link with the view role is recorded
    Given user "Alice" has created folder "linkFolder"
    And user "Alice" has created the following resource link share:
      | resource        | linkFolder |
      | space           | Personal   |
      | permissionsRole | view       |
      | password        | %public%   |
    When the public uploads file "audit.txt" with password "%public%" and content "audit" using the public WebDAV API
    Then the HTTP status code should be "403"
    And there should be an audit record "file.upload" with these fields:
      | field          | value             |
      | outcome        | denied            |
      | outcome.reason | permission_denied |
      | actor.type     | public_link       |
      | target.name    | audit.txt         |
