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
        "status": "reviewed",
        "priority": 3,
        "ratio": 3.50,
        "done": false,
        "due": "2026-10-01T12:00:00+02:00",
        "labels": ["urgent", "customer"],
        "sizes": [1, 2.5]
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
      | sizes    |
      | missing  |
    Then the HTTP status code should be "207"
    And the response should contain the property "status" of the open extension "com.example.project" with value "reviewed" and type ""
    And the response should contain the property "priority" of the open extension "com.example.project" with value "3" and type "xs:double"
    And the response should contain the property "ratio" of the open extension "com.example.project" with value "3.5" and type "xs:double"
    And the response should contain the property "done" of the open extension "com.example.project" with value "false" and type "xs:boolean"
    And the response should contain the property "due" of the open extension "com.example.project" with value "2026-10-01T12:00:00+02:00" and type ""
    And the response should contain the property "labels" of the open extension "com.example.project" with value "urgentcustomer" and type "oc:list"
    And the response should contain the property "sizes" of the open extension "com.example.project" with value "12.5" and type "oc:list"
    And the property "missing" of the open extension "com.example.project" in the response should have the status "404"


  Scenario: properties written over WebDAV are read over the Graph API with their types
    When user "Alice" updates the properties of file "textfile.txt" in space "Personal" in the namespace of the open extension "com.example.project" using the WebDAV API with:
      """
      <d:set><d:prop>
        <p:status>reviewed</p:status>
        <p:untyped>2026-10-01T10:00:00Z</p:untyped>
        <p:priority xsi:type="xs:double">3</p:priority>
        <p:ratio xsi:type="xs:double">3.50</p:ratio>
        <p:done xsi:type="xs:boolean">false</p:done>
        <p:labels xsi:type="oc:list"><oc:item>urgent</oc:item><oc:item>customer</oc:item></p:labels>
        <p:sizes xsi:type="oc:list"><oc:item xsi:type="xs:double">1</oc:item><oc:item xsi:type="xs:double">2.5</oc:item></p:sizes>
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
        "status": "reviewed",
        "untyped": "2026-10-01T10:00:00Z",
        "priority": 3,
        "ratio": 3.5,
        "done": false,
        "labels": ["urgent", "customer"],
        "sizes": [1, 2.5]
      }
      """
    And the open extension in the response should spell '"priority":3'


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
    And the response should contain the property "priority" of the open extension "com.example.project" with value "3" and type "xs:double"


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
    And the response should contain the property "priority" of the open extension "com.example.project" with value "3" and type "xs:double"
    And the response should contain the property "note" of the open extension "com.example.project" with value "from webdav" and type ""


  Scenario: a property written with another type over the other protocol takes the new type
    Given user "Alice" has set the open extension "com.example.project" of file "textfile.txt" in space "Personal" using the Graph API to:
      """
      {"priority": 3, "status": "reviewed"}
      """
    # without a type the value is a string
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
    Then the response should contain the property "priority" of the open extension "com.example.project" with value "5" and type "xs:double"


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
        <p:priority xsi:type="xs:double">high</p:priority>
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
      | com.example.project | {"priority": 3, "priority@odata.type": "#Int64"}             |
      | com.example.project | {"labels": ["a", 1]}                                         |
