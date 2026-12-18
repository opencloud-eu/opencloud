Feature: schema extensions of a file over the Graph API and over WebDAV
  As a user
  I want the schema extension properties of a file to be the same over the Graph API and over WebDAV
  So that apps can work with them over either protocol

  Background:
    Given user "Alice" has been created with default attributes
    And using spaces DAV path
    And user "Alice" has uploaded file with content "some content" to "/textfile.txt"


  Scenario: the schema extensions of the configuration are listed
    When user "Alice" lists the schema extensions using the Graph API
    Then the HTTP status code should be "200"
    And the response should be the JSON:
      """
      {
        "value": [
          {
            "id": "contoso_project",
            "description": "Project tracking",
            "targetTypes": ["driveItem"],
            "status": "Available",
            "properties": [
              {"name": "status", "type": "String"},
              {"name": "subject", "type": "String", "@libre.graph.fullText": true},
              {"name": "priority", "type": "Integer"},
              {"name": "ratio", "type": "Double"},
              {"name": "done", "type": "Boolean"},
              {"name": "due", "type": "DateTime"},
              {"name": "labels", "type": "Collection(String)"},
              {"name": "site", "type": "GeoCoordinates", "@libre.graph.deprecated": true}
            ]
          }
        ]
      }
      """
    When user "Alice" gets the schema extension "contoso_other" using the Graph API
    Then the HTTP status code should be "404"


  Scenario: properties written over the Graph API are read over WebDAV with their types
    When user "Alice" updates file "textfile.txt" in space "Personal" using the Graph API with:
      """
      {
        "contoso_project": {
          "status": "reviewed",
          "priority": 3,
          "ratio": 3.0,
          "done": false,
          "due": "2026-10-01T12:00:00+02:00",
          "labels": ["urgent", "customer"],
          "site": {"latitude": 52.5, "longitude": 13.4}
        }
      }
      """
    Then the HTTP status code should be "200"
    And the response should spell '"ratio":3.0'
    When user "Alice" gets the following properties of file "textfile.txt" in space "Personal" in the namespace of the schema extension "contoso_project" using the WebDAV API:
      | status   |
      | priority |
      | ratio    |
      | done     |
      | due      |
      | labels   |
      | site     |
      | subject  |
    Then the HTTP status code should be "207"
    And the response should contain the property "status" of the schema extension "contoso_project" with value "reviewed" and type ""
    And the response should contain the property "priority" of the schema extension "contoso_project" with value "3" and type "xs:integer"
    And the response should contain the property "ratio" of the schema extension "contoso_project" with value "3.0" and type "xs:decimal"
    And the response should contain the property "done" of the schema extension "contoso_project" with value "false" and type "xs:boolean"
    And the response should contain the property "due" of the schema extension "contoso_project" with value "2026-10-01T10:00:00Z" and type "xs:dateTime"
    And the response should contain the property "labels" of the schema extension "contoso_project" with value "urgentcustomer" and type "oc:list"
    And the response should contain the property "site" of the schema extension "contoso_project" with value "52.513.4" and type "oc:geoCoordinates"
    And the property "subject" of the schema extension "contoso_project" in the response should have the status "404"


  Scenario: properties written over WebDAV take their type from the definition and are read over the Graph API
    When user "Alice" updates the properties of file "textfile.txt" in space "Personal" in the namespace of the schema extension "contoso_project" using the WebDAV API with:
      """
      <d:set><d:prop>
        <p:status>reviewed</p:status>
        <p:priority>3</p:priority>
        <p:ratio>3.0</p:ratio>
        <p:done>false</p:done>
        <p:due>2026-10-01T12:00:00+02:00</p:due>
        <p:labels><oc:item>urgent</oc:item><oc:item>customer</oc:item></p:labels>
        <p:site><oc:latitude>52.5</oc:latitude><oc:longitude>13.4</oc:longitude></p:site>
      </d:prop></d:set>
      """
    Then the HTTP status code should be "207"
    And the property "priority" of the schema extension "contoso_project" in the response should have the status "200"
    When user "Alice" gets file "textfile.txt" in space "Personal" using the Graph API selecting "contoso_project"
    Then the HTTP status code should be "200"
    And the schema extension "contoso_project" in the response should be:
      """
      {
        "status": "reviewed",
        "priority": 3,
        "ratio": 3.0,
        "done": false,
        "due": "2026-10-01T10:00:00Z",
        "labels": ["urgent", "customer"],
        "site": {"latitude": 52.5, "longitude": 13.4}
      }
      """
    And the response should spell '"ratio":3.0'


  Scenario: the data of a schema extension is returned only when it is selected
    Given user "Alice" has updated file "textfile.txt" in space "Personal" using the Graph API with:
      """
      {"contoso_project": {"status": "reviewed"}}
      """
    When user "Alice" gets file "textfile.txt" in space "Personal" using the Graph API selecting "@libre.graph.shareTypes"
    Then the HTTP status code should be "200"
    And the response should not contain the schema extension "contoso_project"


  Scenario: both protocols write to the same schema extension without losing the properties of the other
    Given user "Alice" has updated file "textfile.txt" in space "Personal" using the Graph API with:
      """
      {"contoso_project": {"status": "reviewed", "priority": 3}}
      """
    And user "Alice" has updated the properties of file "textfile.txt" in space "Personal" in the namespace of the schema extension "contoso_project" using the WebDAV API with:
      """
      <d:set><d:prop><p:subject>from webdav</p:subject></d:prop></d:set>
      """
    When user "Alice" updates file "textfile.txt" in space "Personal" using the Graph API with:
      """
      {"contoso_project": {"status": "approved"}}
      """
    Then the HTTP status code should be "200"
    And the schema extension "contoso_project" in the response should be:
      """
      {"status": "approved", "priority": 3, "subject": "from webdav"}
      """
    When user "Alice" gets the following properties of file "textfile.txt" in space "Personal" in the namespace of the schema extension "contoso_project" using the WebDAV API:
      | status   |
      | priority |
      | subject  |
    Then the response should contain the property "status" of the schema extension "contoso_project" with value "approved" and type ""
    And the response should contain the property "priority" of the schema extension "contoso_project" with value "3" and type "xs:integer"
    And the response should contain the property "subject" of the schema extension "contoso_project" with value "from webdav" and type ""


  Scenario: a property removed over one protocol is gone over the other
    Given user "Alice" has updated file "textfile.txt" in space "Personal" using the Graph API with:
      """
      {"contoso_project": {"status": "reviewed", "priority": 3, "subject": "x"}}
      """
    When user "Alice" updates file "textfile.txt" in space "Personal" using the Graph API with:
      """
      {"contoso_project": {"priority": null}}
      """
    And user "Alice" updates the properties of file "textfile.txt" in space "Personal" in the namespace of the schema extension "contoso_project" using the WebDAV API with:
      """
      <d:remove><d:prop><p:subject/></d:prop></d:remove>
      """
    Then the HTTP status code should be "207"
    When user "Alice" gets file "textfile.txt" in space "Personal" using the Graph API selecting "contoso_project"
    Then the schema extension "contoso_project" in the response should be:
      """
      {"status": "reviewed"}
      """
    When user "Alice" updates file "textfile.txt" in space "Personal" using the Graph API with:
      """
      {"contoso_project": null}
      """
    Then the HTTP status code should be "200"
    And the response should not contain the schema extension "contoso_project"
    When user "Alice" gets the following properties of file "textfile.txt" in space "Personal" in the namespace of the schema extension "contoso_project" using the WebDAV API:
      | status |
    Then the property "status" of the schema extension "contoso_project" in the response should have the status "404"
    When user "Alice" gets file "textfile.txt" in space "Personal" using the Graph API selecting "contoso_project"
    Then the HTTP status code should be "200"
    And the response should not contain the schema extension "contoso_project"


  Scenario: a value of another type over WebDAV fails the whole request
    When user "Alice" updates the properties of file "textfile.txt" in space "Personal" in the namespace of the schema extension "contoso_project" using the WebDAV API with:
      """
      <d:set><d:prop>
        <p:status>reviewed</p:status>
        <p:priority>high</p:priority>
      </d:prop></d:set>
      """
    Then the HTTP status code should be "207"
    And the property "priority" of the schema extension "contoso_project" in the response should have the status "422"
    And the property "status" of the schema extension "contoso_project" in the response should have the status "424"
    When user "Alice" gets file "textfile.txt" in space "Personal" using the Graph API selecting "contoso_project"
    Then the response should not contain the schema extension "contoso_project"


  Scenario: a property that is not defined is rejected over WebDAV
    When user "Alice" updates the properties of file "textfile.txt" in space "Personal" in the namespace of the schema extension "contoso_project" using the WebDAV API with:
      """
      <d:set><d:prop><p:owner>alice</p:owner></d:prop></d:set>
      """
    Then the HTTP status code should be "207"
    And the property "owner" of the schema extension "contoso_project" in the response should have the status "422"
    When user "Alice" updates the properties of file "textfile.txt" in space "Personal" in the namespace of the schema extension "contoso_other" using the WebDAV API with:
      """
      <d:set><d:prop><p:status>reviewed</p:status></d:prop></d:set>
      """
    Then the HTTP status code should be "207"
    And the property "status" of the schema extension "contoso_other" in the response should have the status "422"


  Scenario Outline: an invalid request over the Graph API is rejected
    When user "Alice" updates file "textfile.txt" in space "Personal" using the Graph API with:
      """
      <body>
      """
    Then the HTTP status code should be "400"
    Examples:
      | body                                                  |
      | {"contoso_other": {"status": "x"}}                    |
      | {"contoso_project": {"owner": "alice"}}               |
      | {"contoso_project": {"priority": "high"}}             |
      | {"contoso_project": {"priority": 3.5}}                |
      | {"contoso_project": {"due": "next week"}}             |
      | {"contoso_project": {"labels": ["a", 1]}}             |
      | {"contoso_project": {"site": {"latitude": 52.5}}}     |
      | {"contoso_project": {"status": "x"}, "name": "b.txt"} |
      | {"name": "b.txt"}                                     |


  Scenario: both searches find a property whichever protocol wrote it
    Given user "Alice" has uploaded file with content "other content" to "/other.txt"
    And user "Alice" has updated file "textfile.txt" in space "Personal" using the Graph API with:
      """
      {"contoso_project": {"priority": 3, "status": "Bauantrag", "subject": "Bauantrag Schmidt"}}
      """
    And user "Alice" has updated the properties of file "other.txt" in space "Personal" in the namespace of the schema extension "contoso_project" using the WebDAV API with:
      """
      <d:set><d:prop>
        <p:priority>9</p:priority>
        <p:status>Bauantrag</p:status>
      </d:prop></d:set>
      """
    When user "Alice" searches for "contoso_project.priority:3" using the WebDAV API
    Then the HTTP status code should be "207"
    And the search result of user "Alice" should contain only these files:
      | textfile.txt |
    When user "Alice" searches for "contoso_project.status:bauantrag" using the WebDAV API
    Then the search result of user "Alice" should contain only these files:
      | textfile.txt |
      | other.txt    |
    # only the property that takes part in the full text search is found without its name
    When user "Alice" searches for "extensions:bauantrag" using the WebDAV API
    Then the search result of user "Alice" should contain only these files:
      | textfile.txt |
    When user "Alice" searches for "content:bauantrag" using the WebDAV API
    Then the search result of user "Alice" should contain only these files:
      | textfile.txt |
    When user "Alice" searches for "bauantrag" using the WebDAV API
    Then the search result of user "Alice" should contain only these files:
      | textfile.txt |
    When user "Alice" searches for "contoso_project.priority>5" using the Graph API with the fields "contoso_project"
    Then the HTTP status code should be "200"
    And the Graph search result should contain only these files:
      | other.txt |
    And file "other.txt" in the Graph search result should have the schema extension "contoso_project":
      """
      {"priority": 9, "status": "Bauantrag"}
      """
    When user "Alice" searches for "contoso_project.priority>=3" using the Graph API with the fields "contoso_project"
    Then the Graph search result should contain only these files:
      | textfile.txt |
      | other.txt    |
    When user "Alice" searches for "content:schmidt" using the Graph API with the fields "contoso_project"
    Then the Graph search result should contain only these files:
      | textfile.txt |
    And file "textfile.txt" in the Graph search result should have the summary "Bauantrag <mark>Schmidt</mark>"
    And file "textfile.txt" in the Graph search result should have the schema extension "contoso_project":
      """
      {"priority": 3, "status": "Bauantrag", "subject": "Bauantrag Schmidt"}
      """
