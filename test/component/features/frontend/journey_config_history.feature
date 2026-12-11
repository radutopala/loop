@frontend @slow @config-history
Feature: Config History Journey
  End-to-end journey through Settings > History: picking a revision shows
  its diff, "Diff against" compares it with another revision, restoring
  one writes it back, and the searchable file list shows the history of the
  files the config points at.

  Scenario: Compare two revisions and restore one
    Given I remember the newest global config revision as "before"
    And I save the global config via API with the line "// bdd journey first" appended
    And I remember the newest global config revision as "first"
    And I save the global config via API with the line "// bdd journey second" appended
    And I remember the newest global config revision as "second"
    And I open the app in a browser
    And I wait for text "Settings" to appear

    When I open the settings panel and select "History"
    Then I wait for text "Global Config History" to appear

    # The newest revision shows at first, with what it changed from the one
    # before it.
    And the element "[data-testid='config-history-diff-caption']" should contain text "Changes from #{rev:first} to #{rev:second}"
    And the element "[data-testid='config-history-diff']" should contain text "+// bdd journey second"
    # The diff fills the panel instead of a fixed short box.
    And I wait for "[data-testid='config-history-diff']" to be at least 400px tall

    # Diff against another revision.
    When I select "{rev:before}" from "[data-testid='config-history-against']"
    Then the element "[data-testid='config-history-diff-caption']" should contain text "Changes from #{rev:before} to #{rev:second}"
    And the element "[data-testid='config-history-diff']" should contain text "+// bdd journey first"
    And the element "[data-testid='config-history-diff']" should contain text "+// bdd journey second"

    # Restore the revision from before the journey.
    When I click config history revision "before"
    And I click button "Restore this version" in the settings panel
    Then the element "[data-testid='config-history-item']" should contain text "Restored #{rev:before}"
    And the global config history should start with sources "restore:{rev:before}"
    And a GET to "/api/config" should soon not contain "bdd journey"

  # The daemon's scan records edits made outside Loop each minute (each
  # second in these tests: LOOP_SCAN_INTERVAL).
  Scenario: Pick a template file and restore it after it was deleted
    Given I write "bdd journey prompt" to the global loop file "templates/bdd-journey.md" outside Loop
    And I remember the newest revision of the global loop file "templates/bdd-journey.md" as "prompt"
    And I delete the global loop file "templates/bdd-journey.md" outside Loop
    And I open the app in a browser
    And I wait for text "Settings" to appear

    When I open the settings panel and select "History"
    Then I wait for text "Global Config History" to appear
    And I wait for "[data-testid='config-history-file'][data-file='config.json'][aria-current='true']" to be visible
    And I wait for "[data-testid='config-history-file'][data-file='templates/bdd-journey.md']" to be visible
    # A search leaves only the files whose path matches.
    When I type "templates bdd-journey" into "[data-testid='config-history-file-search']"
    Then I wait up to "10s" for "[data-testid='config-history-file'][data-file='config.json']" to disappear
    When I click on "[data-testid='config-history-file'][data-file='templates/bdd-journey.md']"
    Then I wait for "[data-testid='config-history-missing']" to be visible
    # Its newest revision shows without picking it.
    And the element "[data-testid='config-history-diff-caption']" should contain text "#{rev:prompt}"
    And the element "[data-testid='config-history-diff']" should contain text "+bdd journey prompt"
    When I click button "Restore this version" in the settings panel
    Then I wait up to "10s" for "[data-testid='config-history-missing']" to disappear
    And the global loop file "templates/bdd-journey.md" should contain "bdd journey prompt"
    And I delete the global loop file "templates/bdd-journey.md" outside Loop
