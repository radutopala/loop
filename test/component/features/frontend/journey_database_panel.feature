@frontend @slow @database
Feature: Database Panel Journey
  A SQLite file in the workspace opens in the Database panel from the
  Files menu: its tables are listed, a table pages, sorts and filters on
  the server, and the console runs statements but refuses writes.

  Scenario: Browse a SQLite file's tables and query it read-only
    Given I set up a test channel via API for git repo "bdd-database"
    And I create a SQLite database "app.db" in the repo
    And I open the app in a browser
    And I wait for text "bdd-database" to appear

    When I click on "bdd-database" in the sidebar
    And I wait for "textarea" to be visible
    And I click on "[data-testid='layout-tab-Editor']"
    And I wait for text "app.db" to appear
    And I right-click on the element with text "app.db"
    And I click on "Open in Database" in the context menu

    # The schema lists both tables
    Then I wait for "[data-testid='database-panel']" to be visible
    And I wait for "[data-testid='db-object'][data-name='authors']" to be visible
    And the element "[data-testid='db-object'][data-name='events']" should be visible

    # A table opens a page of 500 rows
    When I click on "[data-testid='db-object'][data-name='events']"
    Then I wait for text "1–500 of 600" to appear

    # The second click on a header sorts descending, on the server
    When I click on "[data-testid='db-grid-header']"
    And I click on "[data-testid='db-grid-header']"
    Then the element "[data-testid='db-grid-header'][aria-sort='descending']" should be visible
    And the element "[data-testid='db-grid-row']" should contain text "event 600"

    # Paging
    When I click on "button[aria-label='Next page']"
    Then I wait for text "501–600 of 600" to appear

    # A WHERE filter applies on Enter
    When I type "n <= 10" into "[data-testid='db-where']"
    And I press Enter
    Then I wait for text "1–10 of 10" to appear

    # The console runs a statement
    When I click on "[data-testid='db-tab-console']"
    And I type "SELECT name FROM authors ORDER BY name" into the database console
    And I click on "[data-testid='db-run']"
    Then I wait for text "3 rows" to appear
    And the element "[data-testid='db-console-grid']" should contain text "Ann"

    # And refuses a write
    When I type "DELETE FROM authors" into the database console
    And I click on "[data-testid='db-run']"
    Then I wait for "[data-testid='db-console-error']" to be visible
    And the element "[data-testid='db-console-error']" should contain text "only reads"

  Scenario: Open a CSV file from the editor as a one-table database
    Given I set up a test channel via API for git repo "bdd-database-csv"
    And I create a file "sales.csv" in the repo with:
      """
      id;region;amount;zip
      1;north;12.5;01234
      2;south;;02000
      3;north;7;12345
      """
    And I open the app in a browser
    And I wait for text "bdd-database-csv" to appear

    When I click on "bdd-database-csv" in the sidebar
    And I wait for "textarea" to be visible
    And I click on "[data-testid='layout-tab-Editor']"
    And I wait for text "sales.csv" to appear
    And I open the file "sales.csv" in the editor tree
    And I click on "[data-testid='editor-open-database']"

    # The file is one table, named after it
    Then I wait for "[data-testid='database-panel']" to be visible
    And I wait for "[data-testid='db-object'][data-name='sales']" to be visible

    # Its columns are typed from the values; a leading zero keeps text
    When I click on "[data-testid='db-tab-console']"
    And I type "SELECT region, sum(amount), typeof(zip) FROM sales GROUP BY region ORDER BY region" into the database console
    And I click on "[data-testid='db-run']"
    Then I wait for text "2 rows" to appear
    And the element "[data-testid='db-console-grid']" should contain text "19.5"
    And the element "[data-testid='db-console-grid']" should contain text "text"
