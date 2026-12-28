Feature: download a drive item via the content endpoint of the Graph API
  As a client
  I want the content endpoint of a drive item to redirect to a signed download URL
  So that I can download the file without sending credentials

  Background:
    Given user "Alice" has been created with default attributes
    And user "Alice" has uploaded file with content "hello" to "file.txt"


  Scenario: follow the content redirect without credentials
    When user "Alice" downloads file "file.txt" of space "Personal" via the content redirect of the Graph API
    Then the HTTP status code should be "200"
    And the downloaded content should be "hello"
