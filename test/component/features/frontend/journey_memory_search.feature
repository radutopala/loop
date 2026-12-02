@frontend @slow @memorysearch
Feature: Memory Panel Search
  The Memory panel's sidebar searches its files by name, and with the
  contents toggle inside them, listing the matching lines by file. A match
  opens its file at its line.

  Scenario: Searching memory files by name and by content
    Given I set up a test channel via API for git repo "bdd-memory-search"
    And I create a file "notes/alpha.md" in the repo with:
      """
      # Alpha
      a needle here
      """
    And I create a file "notes/beta.md" in the repo with:
      """
      first
      second
      the Needle there
      """
    And I create a file "gamma.md" in the repo with:
      """
      nothing to see
      """
    And the memory index has the repo file "notes/alpha.md"
    And the memory index has the repo file "notes/beta.md"
    And the memory index has the repo file "gamma.md"
    And I open the app in a browser
    And I wait for text "bdd-memory-search" to appear
    When I click on "bdd-memory-search" in the sidebar
    And I wait for "textarea" to be visible
    And I click on "[data-testid='layout-tab-Memory']"
    And I wait for "[data-testid='memory-search']" to be visible

    # The name search lists the files whose path matches
    When I type "beta" into "[data-testid='memory-search']"
    Then I wait for "[data-testid='memory-search-result'][data-path$='/notes/beta.md']" to be visible
    And the element "[data-testid='memory-search-result'][data-path$='/notes/alpha.md']" should not exist
    And the element "[data-testid='memory-search-result'][data-path$='/gamma.md']" should not exist
    When I click on "[data-testid='memory-search-result'][data-path$='/notes/beta.md']"
    Then I wait for text "the Needle there" to appear
    When I clear the "[data-testid='memory-search']" field
    Then I wait up to "5s" for "[data-testid='memory-search-result']" to disappear

    # The content search lists the matching lines by file
    When I click on "[data-testid='memory-search-contents']"
    And I type "needle" into "[data-testid='memory-search']"
    Then I wait for "[data-testid='content-search-file'][data-path$='/notes/alpha.md']" to be visible
    And I wait for "[data-testid='content-search-file'][data-path$='/notes/beta.md']" to be visible
    And the element "[data-testid='content-search-file'][data-path$='/gamma.md']" should not exist
    And the element "[data-testid='content-search-summary']" should contain text "2 matches in 2 files"

    # Match case leaves out the capitalised one
    When I click on "[data-testid='memory-search-case']"
    Then I wait up to "5s" for "[data-testid='content-search-file'][data-path$='/notes/beta.md']" to disappear
    And the element "[data-testid='content-search-summary']" should contain text "1 match in 1 file"
    When I click on "[data-testid='memory-search-case']"
    Then I wait for "[data-testid='content-search-file'][data-path$='/notes/beta.md']" to be visible

    # A match opens its file with the cursor on its line
    When I click on "[data-testid='content-search-file'][data-path$='/notes/alpha.md'] [data-testid='content-search-match'][data-line='2']"
    Then the code editor cursor should be on the line "a needle here"

  Scenario: A UI command opens a memory file at a line, in the Memory tab
    Given I set up a test channel via API for git repo "bdd-memory-ui-open"
    And I create a file "notes/alpha.md" in the repo with:
      """
      # Alpha
      """
    And I create a file "notes/beta.md" in the repo with:
      """
      first
      second
      the third line
      """
    And the memory index has the repo file "notes/alpha.md"
    And the memory index has the repo file "notes/beta.md"
    And I open the app in a browser
    And I wait for text "bdd-memory-ui-open" to appear
    When I click on "bdd-memory-ui-open" in the sidebar
    And I wait for "textarea" to be visible
    Then the element "[data-testid='memory-panel']" should not exist

    # The open tab has no memory pane: the step opens the Memory tab and the file at its line
    When I send a POST request to "/api/ui/commands" with body:
      """
      {"steps": [{"op": "open_memory_file", "path": "{repo_path}/notes/beta.md", "line": 3}]}
      """
    Then the response status should be 200
    And the response JSON "results.0.ok" should be "true"
    And the response JSON "results.0.pane" should be "memory"
    And I wait for "[data-testid='memory-panel']" to be visible
    And I wait for text "the third line" to appear
    And the code editor cursor should be on the line "the third line"

    # A file that isn't one of the channel's memory files is refused
    When I send a POST request to "/api/ui/commands" with body:
      """
      {"steps": [{"op": "open_memory_file", "path": "{repo_path}/README.md"}]}
      """
    Then the response status should be 200
    And the response JSON "results.0.ok" should be "false"
    And the response should contain "no memory file"
