Feature: open extensions of a file over the Graph API and over WebDAV
  As a user
  I want the open extension properties of a file to be the same over the Graph API and over WebDAV
  So that apps can work with them over either protocol

  Background:
    Given user "Alice" has been created with default attributes
    And using spaces DAV path
    And user "Alice" has uploaded file with content "some content" to "/textfile.txt"


  Scenario: properties written over the Graph API are read over WebDAV with their types
    When user "Alice" sets the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API to:
      """
      {
        "status": "reviewed", "status@libre.graph.searchable": true,
        "priority": 3,
        "ratio": 3.0,
        "done": false,
        "due": "2026-10-01T12:00:00+02:00", "due@odata.type": "#DateTimeOffset",
        "labels": ["urgent", "customer"],
        "site": {"latitude": 52.5, "longitude": 13.4}, "site@odata.type": "#microsoft.graph.geoCoordinates"
      }
      """
    Then the HTTP status code should be "201"
    When user "Alice" gets the following properties of file "textfile.txt" in space "Personal" in the namespace of the open extension "com.example.project" using the WebDAV API:
      | status   |
      | priority |
      | ratio    |
      | done     |
      | due      |
      | labels   |
      | site     |
      | missing  |
    Then the HTTP status code should be "207"
    And the response should contain the property "status" of the open extension "com.example.project" with value "reviewed" and type ""
    And the property "status" of the open extension "com.example.project" in the response should be marked as searchable
    And the response should contain the property "priority" of the open extension "com.example.project" with value "3" and type "xs:integer"
    And the response should contain the property "ratio" of the open extension "com.example.project" with value "3.0" and type "xs:decimal"
    And the response should contain the property "done" of the open extension "com.example.project" with value "false" and type "xs:boolean"
    And the response should contain the property "due" of the open extension "com.example.project" with value "2026-10-01T10:00:00Z" and type "xs:dateTime"
    And the response should contain the property "labels" of the open extension "com.example.project" with value "urgentcustomer" and type "oc:list"
    And the property "labels" of the open extension "com.example.project" in the response should not be marked as searchable
    And the response should contain the property "site" of the open extension "com.example.project" with value "52.513.4" and type "oc:geoCoordinates"
    And the property "missing" of the open extension "com.example.project" in the response should have the status "404"


  Scenario: properties written over WebDAV are read over the Graph API with their types
    When user "Alice" updates the properties of file "textfile.txt" in space "Personal" in the namespace of the open extension "com.example.project" using the WebDAV API with:
      """
      <d:set><d:prop>
        <p:status oc:searchable="true">reviewed</p:status>
        <p:untyped>2026-10-01T10:00:00Z</p:untyped>
        <p:priority xsi:type="xs:integer">3</p:priority>
        <p:ratio xsi:type="xs:decimal">3.0</p:ratio>
        <p:done xsi:type="xs:boolean">false</p:done>
        <p:due xsi:type="xs:dateTime">2026-10-01T12:00:00+02:00</p:due>
        <p:labels xsi:type="oc:list"><oc:item>urgent</oc:item><oc:item>customer</oc:item></p:labels>
        <p:site xsi:type="oc:geoCoordinates"><oc:latitude>52.5</oc:latitude><oc:longitude>13.4</oc:longitude></p:site>
      </d:prop></d:set>
      """
    Then the HTTP status code should be "207"
    And the property "priority" of the open extension "com.example.project" in the response should have the status "200"
    When user "Alice" gets the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API
    Then the HTTP status code should be "200"
    And the open extension in the response should be:
      """
      {
        "extensionName": "com.example.project",
        "status": "reviewed", "status@libre.graph.searchable": true,
        "untyped": "2026-10-01T10:00:00Z",
        "priority": 3,
        "ratio": 3.0,
        "done": false,
        "due": "2026-10-01T10:00:00Z", "due@odata.type": "#DateTimeOffset",
        "labels": ["urgent", "customer"],
        "site": {"latitude": 52.5, "longitude": 13.4}, "site@odata.type": "#microsoft.graph.geoCoordinates"
      }
      """
    And the open extension in the response should spell '"ratio":3.0'


  Scenario: an extension is created with POST and updated with PATCH
    When user "Alice" creates an open extension of file "textfile.txt" in space "Personal" using the Graph API with:
      """
      {
        "@odata.type": "microsoft.graph.openTypeExtension",
        "extensionName": "com.example.project",
        "status": "reviewed",
        "priority": 3
      }
      """
    Then the HTTP status code should be "201"
    And the open extension in the response should be:
      """
      {"extensionName": "com.example.project", "status": "reviewed", "priority": 3}
      """
    When user "Alice" creates an open extension of file "textfile.txt" in space "Personal" using the Graph API with:
      """
      {"extensionName": "com.example.project", "status": "again"}
      """
    Then the HTTP status code should be "409"
    When user "Alice" updates the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API with:
      """
      {"status": "approved"}
      """
    Then the HTTP status code should be "200"
    And the open extension in the response should be:
      """
      {"extensionName": "com.example.project", "status": "approved", "priority": 3}
      """
    When user "Alice" updates the open extension "com.example.other" of file "textfile.txt" in space "Personal" using the Graph API with:
      """
      {"status": "approved"}
      """
    Then the HTTP status code should be "404"
    When user "Alice" gets the following properties of file "textfile.txt" in space "Personal" in the namespace of the open extension "com.example.project" using the WebDAV API:
      | status   |
      | priority |
    Then the response should contain the property "status" of the open extension "com.example.project" with value "approved" and type ""
    And the response should contain the property "priority" of the open extension "com.example.project" with value "3" and type "xs:integer"


  Scenario: both protocols write to the same extension without losing the properties of the other
    Given user "Alice" has set the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API to:
      """
      {"status": "reviewed", "priority": 3}
      """
    And user "Alice" has updated the properties of file "textfile.txt" in space "Personal" in the namespace of the open extension "com.example.project" using the WebDAV API with:
      """
      <d:set><d:prop><p:note>from webdav</p:note></d:prop></d:set>
      """
    When user "Alice" sets the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API to:
      """
      {"status": "approved"}
      """
    Then the HTTP status code should be "200"
    And the open extension in the response should be:
      """
      {"extensionName": "com.example.project", "status": "approved", "priority": 3, "note": "from webdav"}
      """
    When user "Alice" gets the following properties of file "textfile.txt" in space "Personal" in the namespace of the open extension "com.example.project" using the WebDAV API:
      | status   |
      | priority |
      | note     |
    Then the response should contain the property "status" of the open extension "com.example.project" with value "approved" and type ""
    And the response should contain the property "priority" of the open extension "com.example.project" with value "3" and type "xs:integer"
    And the response should contain the property "note" of the open extension "com.example.project" with value "from webdav" and type ""


  Scenario: a property written with another type over the other protocol takes the new type
    Given user "Alice" has set the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API to:
      """
      {"priority": 3, "status": "reviewed", "status@libre.graph.searchable": true}
      """
    # without a type the value is a string, without the mark it is not searchable
    And user "Alice" has updated the properties of file "textfile.txt" in space "Personal" in the namespace of the open extension "com.example.project" using the WebDAV API with:
      """
      <d:set><d:prop><p:priority>4</p:priority><p:status>reviewed</p:status></d:prop></d:set>
      """
    When user "Alice" gets the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API
    Then the open extension in the response should be:
      """
      {"extensionName": "com.example.project", "priority": "4", "status": "reviewed"}
      """
    And the open extension in the response should spell '"priority":"4"'
    When user "Alice" sets the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API to:
      """
      {"priority": 5}
      """
    And user "Alice" gets the following properties of file "textfile.txt" in space "Personal" in the namespace of the open extension "com.example.project" using the WebDAV API:
      | priority |
    Then the response should contain the property "priority" of the open extension "com.example.project" with value "5" and type "xs:integer"


  Scenario: a property removed over one protocol is gone over the other
    Given user "Alice" has set the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API to:
      """
      {"status": "reviewed", "priority": 3, "note": "x"}
      """
    When user "Alice" sets the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API to:
      """
      {"priority": null}
      """
    And user "Alice" updates the properties of file "textfile.txt" in space "Personal" in the namespace of the open extension "com.example.project" using the WebDAV API with:
      """
      <d:remove><d:prop><p:note/></d:prop></d:remove>
      """
    Then the HTTP status code should be "207"
    When user "Alice" gets the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API
    Then the open extension in the response should be:
      """
      {"extensionName": "com.example.project", "status": "reviewed"}
      """
    When user "Alice" deletes the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API
    Then the HTTP status code should be "204"
    When user "Alice" gets the following properties of file "textfile.txt" in space "Personal" in the namespace of the open extension "com.example.project" using the WebDAV API:
      | status |
    Then the property "status" of the open extension "com.example.project" in the response should have the status "404"
    When user "Alice" gets the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API
    Then the HTTP status code should be "404"


  Scenario: an invalid value over WebDAV fails the whole request
    When user "Alice" updates the properties of file "textfile.txt" in space "Personal" in the namespace of the open extension "com.example.project" using the WebDAV API with:
      """
      <d:set><d:prop>
        <p:status>reviewed</p:status>
        <p:priority xsi:type="xs:integer">high</p:priority>
      </d:prop></d:set>
      """
    Then the HTTP status code should be "207"
    And the property "priority" of the open extension "com.example.project" in the response should have the status "422"
    And the property "status" of the open extension "com.example.project" in the response should have the status "424"
    When user "Alice" gets the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API
    Then the HTTP status code should be "404"


  Scenario Outline: an invalid request over the Graph API is rejected
    When user "Alice" sets the open extension "<extension>" of file "textfile.txt" in space "Personal" using the Graph API to:
      """
      <body>
      """
    Then the HTTP status code should be "400"
    Examples:
      | extension           | body                                                         |
      | com.example.project | {"due.date": "x"}                                            |
      | com.example.project | {"due-date": "x"}                                            |
      | project             | {"status": "x"}                                              |
      | com.example.project | {"assignee": {"name": "alice"}}                              |
      | com.example.project | {"due": "next week", "due@odata.type": "#DateTimeOffset"}    |
      | com.example.project | {"priority": 3, "priority@libre.graph.searchable": true}     |
      | com.example.project | {"labels": ["a", 1]}                                         |


  Scenario: both searches find a property whichever protocol wrote it
    Given user "Alice" has uploaded file with content "other content" to "/other.txt"
    And user "Alice" has set the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API to:
      """
      {"priority": 3, "subject": "Bauantrag", "subject@libre.graph.searchable": true}
      """
    And user "Alice" has updated the properties of file "other.txt" in space "Personal" in the namespace of the open extension "com.example.project" using the WebDAV API with:
      """
      <d:set><d:prop>
        <p:priority xsi:type="xs:integer">9</p:priority>
        <p:subject>Bauantrag</p:subject>
      </d:prop></d:set>
      """
    When user "Alice" searches for "extensions.com.example.project.priority>5" using the WebDAV API
    Then the HTTP status code should be "207"
    And the search result of user "Alice" should contain only these files:
      | other.txt |
    When user "Alice" searches for "extensions.com.example.project.priority:3" using the WebDAV API
    Then the search result of user "Alice" should contain only these files:
      | textfile.txt |
    When user "Alice" searches for "extensions.com.example.project.priority>=3" using the WebDAV API
    Then the search result of user "Alice" should contain only these files:
      | textfile.txt |
      | other.txt    |
    When user "Alice" searches for "extensions.com.example.project.subject:bauantrag" using the WebDAV API
    Then the search result of user "Alice" should contain only these files:
      | textfile.txt |
      | other.txt    |
    # only the value that is marked as searchable is found without its property
    When user "Alice" searches for "extensions:bauantrag" using the WebDAV API
    Then the search result of user "Alice" should contain only these files:
      | textfile.txt |
    When user "Alice" searches for "extensions.com.example.project.priority>5" using the Graph API with the open extensions of the hits
    Then the HTTP status code should be "200"
    And the Graph search result should contain only these files:
      | other.txt |
    And file "other.txt" in the Graph search result should have the open extension:
      """
      {"extensionName": "com.example.project", "priority": 9, "subject": "Bauantrag"}
      """
    When user "Alice" searches for "extensions.com.example.project.subject:bauantrag" using the Graph API with the open extensions of the hits
    Then the Graph search result should contain only these files:
      | textfile.txt |
      | other.txt    |
    When user "Alice" searches for "extensions:bauantrag" using the Graph API with the open extensions of the hits
    Then the Graph search result should contain only these files:
      | textfile.txt |
    And file "textfile.txt" in the Graph search result should have the open extension:
      """
      {"extensionName": "com.example.project", "priority": 3, "subject": "Bauantrag", "subject@libre.graph.searchable": true}
      """
