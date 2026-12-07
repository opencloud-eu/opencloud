@ocm
Feature: A folder owner updates a federated user's role and removes access

  Background:
    Given user "Alice" has been created with default attributes
    And using server "REMOTE"
    And user "Brian" has been created with default attributes


  Scenario Outline: An editor can write the folder and the owner sees the new file before withdrawing it
    Given using spaces DAV path
    And using server "<owner server>"
    And "<owner>" has created the federation share invitation
    When "<recipient>" sends an unsigned acceptance for the last federation share invitation
    Then the HTTP status code should be "403"
    And the JSON data of the response should match
      """
      {
        "type": "object",
        "required": ["code", "message"],
        "properties": {
          "code": {"const": "UNTRUSTED_SERVICE"},
          "message": {"const": "invalid HTTP signature"}
        }
      }
      """
    Given using server "<recipient server>"
    And "<recipient>" has accepted invitation
    And using server "<owner server>"
    And user "<owner>" has created a folder "FOLDER" in space "Personal"
    And user "<owner>" has sent the following resource share invitation to federated user:
      | resource        | FOLDER      |
      | space           | Personal    |
      | sharee          | <recipient> |
      | shareType       | user        |
      | permissionsRole | Viewer      |
    When user "<owner>" has updated the last resource share with the following properties:
      | permissionsRole | Editor   |
      | space           | Personal |
      | resource        | FOLDER   |
    And using server "<recipient server>"
    And user "<recipient>" uploads a file with content "new bytes" to "file.txt" inside federated share "FOLDER" via TUS using the WebDAV API
    Then for user "<recipient>" the content of file "file.txt" of federated share "FOLDER" should be "new bytes"
    And using server "<owner server>"
    And the content of file "FOLDER/file.txt" for user "<owner>" should be "new bytes"
    When user "<owner>" removes the access of user "<recipient>" from resource "FOLDER" of space "Personal" using the Graph API
    Then the HTTP status code should be "204"
    And using server "<recipient server>"
    And user "<recipient>" should not have a federated share "FOLDER" shared by user "<owner>" from space "Personal"

    Examples:
      | owner server | recipient server | owner | recipient |
      | LOCAL        | REMOTE           | Alice | Brian     |
      | REMOTE       | LOCAL            | Brian | Alice     |
