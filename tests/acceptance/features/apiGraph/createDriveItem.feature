Feature: create drive items using the Graph API
  As a user
  I want to create folders and empty files with a POST request to the children of a drive item
  So that I can create them, together with missing parent folders, in a single request

  The parent is the drive root, an item addressed by its id, or a colon path below one of them:

    /graph/v1beta1/drives/{driveID}/root/children
    /graph/v1beta1/drives/{driveID}/items/{itemID}/children
    /graph/v1beta1/drives/{driveID}/root:/<path>:/children
    /graph/v1beta1/drives/{driveID}/items/{itemID}:/<path>:/children

  Background:
    Given using spaces DAV path
    And user "Alice" has been created with default attributes
    And user "Alice" has created folder "folder1"
    And user "Alice" has uploaded file with content "hello" to "folder1/file.txt"


  Scenario: create a folder in the root of a space
    When user "Alice" creates the following drive item using the Graph API:
      | space | Personal  |
      | name  | newFolder |
      | type  | folder    |
    Then the HTTP status code should be "201"
    And the JSON data of the response should match
      """
      {
        "type": "object",
        "required": ["id", "name", "folder", "parentReference"],
        "properties": {
          "id": {
            "type": "string",
            "pattern": "^%file_id_pattern%$"
          },
          "name": {
            "const": "newFolder"
          }
        }
      }
      """
    And for user "Alice" the space "Personal" should contain these entries:
      | newFolder |


  Scenario: create an empty file below a folder
    When user "Alice" creates the following drive item using the Graph API:
      | space  | Personal |
      | parent | folder1  |
      | name   | new.txt  |
      | type   | file     |
    Then the HTTP status code should be "201"
    And the JSON data of the response should match
      """
      {
        "type": "object",
        "required": ["id", "name", "file", "parentReference"],
        "properties": {
          "name": {
            "const": "new.txt"
          }
        }
      }
      """
    And for user "Alice" the content of the file "folder1/new.txt" of the space "Personal" should be ""


  Scenario: create a file below a colon path
    When user "Alice" creates the following drive item using the Graph API:
      | space | Personal |
      | path  | folder1  |
      | name  | new.txt  |
      | type  | file     |
    Then the HTTP status code should be "201"
    And for user "Alice" folder "folder1" of the space "Personal" should contain these entries:
      | new.txt |


  Scenario: an existing item is not replaced by default
    When user "Alice" creates the following drive item using the Graph API:
      | space  | Personal |
      | parent | folder1  |
      | name   | file.txt |
      | type   | file     |
    Then the HTTP status code should be "409"
    And for user "Alice" the content of the file "folder1/file.txt" of the space "Personal" should be "hello"


  Scenario: replace an existing item
    When user "Alice" creates the following drive item using the Graph API:
      | space            | Personal |
      | parent           | folder1  |
      | name             | file.txt |
      | type             | file     |
      | conflictBehavior | replace  |
    Then the HTTP status code should be "201"
    And for user "Alice" the content of the file "folder1/file.txt" of the space "Personal" should be ""


  Scenario: an unknown conflict behavior is refused
    When user "Alice" creates the following drive item using the Graph API:
      | space            | Personal |
      | name             | new.txt  |
      | type             | file     |
      | conflictBehavior | rename   |
    Then the HTTP status code should be "400"


  Scenario: missing parent folders are not created by default
    When user "Alice" creates the following drive item using the Graph API:
      | space | Personal         |
      | path  | folder1/new/deep |
      | name  | new.txt          |
      | type  | file             |
    Then the HTTP status code should be "404"
    And for user "Alice" folder "folder1" of the space "Personal" should not contain these entries:
      | new |


  Scenario: create the missing parent folders
    When user "Alice" creates the following drive item using the Graph API:
      | space                  | Personal         |
      | path                   | folder1/new/deep |
      | name                   | new.txt          |
      | type                   | file             |
      | missingParentsBehavior | create           |
    Then the HTTP status code should be "201"
    And for user "Alice" folder "folder1/new/deep" of the space "Personal" should contain these entries:
      | new.txt |


  Scenario: create the missing parent folders below an item
    When user "Alice" creates the following drive item using the Graph API:
      | space                  | Personal  |
      | parent                 | folder1   |
      | path                   | new/deep  |
      | name                   | newFolder |
      | type                   | folder    |
      | missingParentsBehavior | create    |
    Then the HTTP status code should be "201"
    And for user "Alice" folder "folder1/new/deep" of the space "Personal" should contain these entries:
      | newFolder |


  Scenario: an invalid request does not create the missing parent folders
    When user "Alice" creates the following drive item using the Graph API:
      | space                  | Personal |
      | path                   | new/deep |
      | type                   | folder   |
      | missingParentsBehavior | create   |
    Then the HTTP status code should be "400"
    And for user "Alice" the space "Personal" should not contain these entries:
      | new |


  Scenario: missing parent folders are not created along a too deep path
    When user "Alice" creates the following drive item using the Graph API:
      | space                  | Personal                                  |
      | path                   | a/b/c/d/e/f/g/h/i/j/k/l/m/n/o/p/q/r/s/t/u |
      | name                   | new.txt                                   |
      | type                   | file                                      |
      | missingParentsBehavior | create                                    |
    Then the HTTP status code should be "400"
    And for user "Alice" the space "Personal" should not contain these entries:
      | a |


  Scenario: a file cannot be the parent
    When user "Alice" creates the following drive item using the Graph API:
      | space  | Personal         |
      | parent | folder1/file.txt |
      | name   | newFolder        |
      | type   | folder           |
    Then the HTTP status code should be "400"


  Scenario: a file cannot be part of the parent path
    When user "Alice" creates the following drive item using the Graph API:
      | space                  | Personal             |
      | path                   | folder1/file.txt/sub |
      | name                   | newFolder            |
      | type                   | folder               |
      | missingParentsBehavior | create               |
    Then the HTTP status code should be "400"
    And for user "Alice" the content of the file "folder1/file.txt" of the space "Personal" should be "hello"


  Scenario: replace does not unmount a share
    Given user "Brian" has been created with default attributes
    And user "Alice" has sent the following resource share invitation:
      | resource        | folder1  |
      | space           | Personal |
      | sharee          | Brian    |
      | shareType       | user     |
      | permissionsRole | Editor   |
    # the parent is the root item of the Shares space, where the name is the mount point of the share
    When user "Brian" creates the following drive item using the Graph API:
      | space            | Shares  |
      | parent           | Shares  |
      | name             | folder1 |
      | type             | file    |
      | conflictBehavior | replace |
    Then the HTTP status code should be "400"
    And for user "Brian" the space "Shares" should contain these entries:
      | folder1 |


  Scenario: create the missing parent folders in a share
    Given user "Brian" has been created with default attributes
    And user "Alice" has sent the following resource share invitation:
      | resource        | folder1  |
      | space           | Personal |
      | sharee          | Brian    |
      | shareType       | user     |
      | permissionsRole | Editor   |
    When user "Brian" creates the following drive item using the Graph API:
      | space                  | Shares           |
      | path                   | folder1/new/deep |
      | name                   | new.txt          |
      | type                   | file             |
      | missingParentsBehavior | create           |
    Then the HTTP status code should be "201"
    And for user "Alice" folder "folder1/new/deep" of the space "Personal" should contain these entries:
      | new.txt |
