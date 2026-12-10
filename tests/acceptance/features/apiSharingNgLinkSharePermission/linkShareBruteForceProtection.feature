Feature: Brute force protection of password protected link shares
  As a user
  I want my password protected link shares to be blocked after too many wrong passwords
  So that the password cannot be guessed

  Background:
    Given these users have been created with default attributes:
      | username |
      | Alice    |
    And using SharingNG
    And user "Alice" has created folder "FOLDER"
    And user "Alice" has uploaded file with content "to share" to "FOLDER/textfile.txt"
    And user "Alice" has created the following resource link share:
      | resource        | FOLDER   |
      | space           | Personal |
      | permissionsRole | view     |
      | password        | %public% |


  Scenario: a link share is blocked for everyone after too many wrong passwords
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong1" using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong2" using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong3" using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong4" using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong5" using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong6" using the public WebDAV API
    Then the HTTP status code should be "429"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "%public%" using the public WebDAV API
    Then the HTTP status code should be "429"


  Scenario: a link share stays accessible as long as there were not too many wrong passwords
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong1" using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong2" using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong3" using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong4" using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong5" using the public WebDAV API
    Then the HTTP status code should be "401"
    And the public should be able to download file "textfile.txt" from the last link share with password "%public%" and the content should be "to share"


  Scenario: requests without a password are not counted as wrong passwords
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "" using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "" using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "" using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "" using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "" using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "" using the public WebDAV API
    Then the HTTP status code should be "401"
    And the public should be able to download file "textfile.txt" from the last link share with password "%public%" and the content should be "to share"


  Scenario: a link share is blocked after too many wrong passwords in requests with the token of the link as header
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong1" and the token of the link as header using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong2" and the token of the link as header using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong3" and the token of the link as header using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong4" and the token of the link as header using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong5" and the token of the link as header using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong6" and the token of the link as header using the public WebDAV API
    Then the HTTP status code should be "429"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "%public%" and the token of the link as header using the public WebDAV API
    Then the HTTP status code should be "429"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "%public%" using the public WebDAV API
    Then the HTTP status code should be "429"


  Scenario: wrong passwords in requests with the token of the link as header are counted once
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong1" and the token of the link as header using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong2" and the token of the link as header using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong3" and the token of the link as header using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong4" and the token of the link as header using the public WebDAV API
    Then the HTTP status code should be "401"
    When the public tries to download file "textfile.txt" from inside the last public link shared folder with password "wrong5" and the token of the link as header using the public WebDAV API
    Then the HTTP status code should be "401"
    And the public should be able to download file "textfile.txt" from the last link share with password "%public%" and the content should be "to share"
