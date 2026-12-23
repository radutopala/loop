@frontend @sidebar-sessions
Feature: Recent sessions in the sidebar
  The sidebar's Recent tab lists sessions from
  anywhere in it that had activity in the last 48 hours, newest first, with how
  long ago. A session waiting on you or with an agent running counts as
  active now, so it tops the list. Tabs switch between Recent and Tree
  (the channel tree), Tree until one is picked; with nothing recent only
  the tree shows, without tabs. Each tab has its own task-thread filter.

  Background:
    # Recent lists sessions from the whole daemon, so none may be left over.
    Given no channel is left from another scenario

  Scenario: A run keeps a session at the top of Recent
    Given I set up a test channel via API for git repo "bdd-sessions"
    And I open the app in a browser
    And I wait for text "bdd-sessions" to appear

    # Nothing is recent yet: just the tree, no tabs, but the task filter stays.
    Then the element "[data-testid='sidebar-tabs']" should not exist
    And the element "[data-testid='sidebar-hide-tasks']" should be visible

    # A run makes the session recent, which brings the tabs.
    When I inject an agent.status running event
    Then I wait for "[data-testid='sidebar-tab-recent']" to be visible
    When I click on "[data-testid='sidebar-tab-recent']"
    Then I wait for "[data-testid='sidebar-recent']" to be visible
    And the element "[data-testid='sidebar-recent']" should contain text "bdd-sessions"
    And the element "[data-testid='sidebar-recent'] [data-testid='sidebar-session-row'] [data-testid='session-kind-channel']" should be visible

    # Waiting on an approval: it stays in Recent and shows the gate pill.
    When I inject a gate.approval_requested event with req_id "bdd-sessions-gate", source "chat", and target "/tmp/bdd-sessions.txt"
    Then I wait up to "5s" for "[data-testid='sidebar-recent'] [data-pill='gate']" to be visible
    When I inject a gate.approval_resolved event with req_id "bdd-sessions-gate"
    Then the element "[data-testid='sidebar-recent']" should contain text "bdd-sessions"

    # The run ends: it stays the newest in Recent, now with its age.
    When I inject an agent.status completed event
    Then the element "[data-testid='sidebar-recent']" should contain text "bdd-sessions"
    And the element "[data-testid='sidebar-recent'] [data-testid='sidebar-session-row']" should contain text "now"

    # The Tree tab swaps Recent for the tree; the tabs stay.
    When I click on "[data-testid='sidebar-tab-tree']"
    Then the element "[data-testid='sidebar-recent']" should not exist
    And the element "[data-testid='sidebar-tab-recent']" should be visible
    When I click on "[data-testid='sidebar-tab-recent']"
    Then the element "[data-testid='sidebar-recent']" should contain text "bdd-sessions"

    # The task filter is per tab: hiding tasks in Recent leaves Tree's alone.
    When I click on "[data-testid='sidebar-hide-tasks']"
    Then the element "[data-testid='sidebar-hide-tasks'][aria-pressed='true']" should be visible
    When I click on "[data-testid='sidebar-tab-tree']"
    Then the element "[data-testid='sidebar-hide-tasks'][aria-pressed='false']" should be visible
    When I click on "[data-testid='sidebar-tab-recent']"
    Then the element "[data-testid='sidebar-hide-tasks'][aria-pressed='true']" should be visible

    # A session row opens its channel.
    When I click on "[data-testid='sidebar-recent'] [data-testid='sidebar-session-row']"
    Then I wait for "textarea" to be visible

  Scenario: A running session keeps its spinner in Recent next to its pills
    Given I set up a test channel via API for git repo "bdd-sessions-pr"
    And the channel's repo has origin "https://github.com/example/repo.git"
    And gh reports PR #7 with a failing "lint" check
    And the channel list should soon show the current channel's "pr_attention" as "failed"
    And I open the app in a browser
    And I wait for text "bdd-sessions-pr" to appear

    When I inject an agent.status running event
    And I click on "[data-testid='sidebar-tab-recent']"
    Then I wait up to "5s" for "[data-testid='sidebar-recent'] [data-pill='ci']" to be visible
    And the element "[data-testid='sidebar-recent'] [data-testid='session-running']" should be visible

    # An approval holds the agent: its gate pill says so, the run still spins.
    When I inject a gate.approval_requested event with req_id "bdd-sessions-pr-gate", source "chat", and target "/tmp/bdd-sessions-pr.txt"
    Then I wait up to "5s" for "[data-testid='sidebar-recent'] [data-pill='gate']" to be visible
    And the element "[data-testid='sidebar-recent'] [data-testid='session-running']" should be visible

    # The run ends: no spinner, the pills stay.
    When I inject an agent.status completed event
    Then I wait up to "5s" for "[data-testid='sidebar-recent'] [data-testid='session-running']" to disappear
    And the element "[data-testid='sidebar-recent'] [data-pill='ci']" should be visible

  Scenario: A running review keeps a session in Recent with a rev… pill
    Given I set up a test channel via API for git repo "bdd-sessions-review"
    And I open the app in a browser
    And I wait for text "bdd-sessions-review" to appear
    Then the element "[data-testid='sidebar-tabs']" should not exist

    # A review starts: the session becomes recent, running, with the pill.
    When I inject a "review.status" event for the channel with data:
      """
      {"status": "reviewing"}
      """
    Then I wait for "[data-testid='sidebar-tab-recent']" to be visible
    When I click on "[data-testid='sidebar-tab-recent']"
    Then I wait for "[data-testid='sidebar-recent']" to be visible
    And the element "[data-testid='sidebar-recent'] [data-testid='sidebar-session-row']" should contain text "bdd-sessions-review"
    And the element "[data-testid='sidebar-recent'] [data-pill='rev…']" should be visible

    # The review is done: the session stays in Recent, without the pill.
    When I inject a "review.status" event for the channel with data:
      """
      {"status": "ready"}
      """
    Then I wait up to "5s" for "[data-testid='sidebar-recent'] [data-pill='rev…']" to disappear
    And the element "[data-testid='sidebar-recent']" should contain text "bdd-sessions-review"

  Scenario: The tree's lines scroll behind the Recent/Tree tabs
    Given I set up a test channel via API for git repo "bdd-sessions-lines"
    And I create a thread "lines-thread" under the current channel via API
    And I open the app in a browser
    And I wait for text "lines-thread" to appear
    When I inject an agent.status running event
    Then I wait for "[data-testid='sidebar-tab-tree']" to be visible
    When I click on "[data-testid='sidebar-tab-tree']"
    Then the sidebar's tab bar covers a thread's tree line scrolled under it

  Scenario: A worktree thread in Recent has the tree's worktree icon
    Given I set up a test channel via API for git repo "bdd-sessions-wt"
    And I set up a worktree "recent-wt" on branch "main" under the current channel via API
    And I open the app in a browser
    And I wait for text "recent-wt" to appear
    Then the element "[data-testid='session-kind-worktree']" should be visible

    When I inject an agent.status running event for the worktree thread
    Then I wait for "[data-testid='sidebar-tab-recent']" to be visible
    When I click on "[data-testid='sidebar-tab-recent']"
    Then I wait for "[data-testid='sidebar-recent']" to be visible
    And the element "[data-testid='sidebar-recent'] [data-testid='sidebar-session-row'] [data-testid='session-kind-worktree']" should be visible

  Scenario: A plain thread in Recent has a thread icon
    Given I set up a test channel via API for git repo "bdd-sessions-thread"
    And I create a thread "recent-plain" under the current channel via API
    And I open the app in a browser
    And I wait for text "recent-plain" to appear

    When I inject an agent.status running event for the last created thread
    Then I wait for "[data-testid='sidebar-tab-recent']" to be visible
    When I click on "[data-testid='sidebar-tab-recent']"
    Then I wait for "[data-testid='sidebar-recent']" to be visible
    And the element "[data-testid='sidebar-recent'] [data-testid='sidebar-session-row'] [data-testid='session-kind-thread']" should be visible
    And the element "[data-testid='sidebar-tab-recent-count']" should contain text "1"
    # The tree marks threads by indent, not an icon.
    When I click on "[data-testid='sidebar-tab-tree']"
    Then the element "[data-testid='session-kind-thread']" should not exist

  Scenario: The search box's clear button empties the search and keeps focus
    Given I set up a test channel via API for git repo "bdd-sidebar-search"
    And I open the app in a browser
    And I wait for text "bdd-sidebar-search" to appear
    # No text, no clear button.
    Then the element "[data-testid='sidebar-search-clear']" should not exist

    # A search that doesn't match hides the channel and shows the button.
    When I type "zz-no-match" into "input[placeholder='Search...']"
    Then I wait up to "5s" for text "bdd-sidebar-search" to disappear
    And the element "[data-testid='sidebar-search-clear'][aria-label='Clear search']" should be visible

    # Clearing is the same as deleting the text: the channel is back, the
    # button is gone and the input still has focus.
    When I click on "[data-testid='sidebar-search-clear']"
    Then the field "input[placeholder='Search...']" should hold ""
    And I wait for text "bdd-sidebar-search" to appear
    And the element "[data-testid='sidebar-search-clear']" should not exist
    And the focus is in "input[placeholder='Search...']"

  @sidebar-search-fields
  Scenario: The search matches a session's description, ticket and branch
    Given I set up a test channel via API for git repo "bdd-search-fields"
    When I send a POST request to "/api/channels/{channel_id}/description" with body:
      """
      {"description": "Retries the token refresh"}
      """
    Then the response status should be 200
    When I send a POST request to "/api/channels/{channel_id}/ticket" with body:
      """
      {"ticket_url": "https://example.atlassian.net/browse/PROJ-77"}
      """
    Then the response status should be 200
    And I open the app in a browser
    And I wait for text "bdd-search-fields" to appear

    # None of these is in its name.
    When I type "zz-no-match" into "input[placeholder='Search...']"
    Then I wait up to "5s" for text "bdd-search-fields" to disappear
    When I clear and type "token refresh" into "input[placeholder='Search...']"
    Then I wait for text "bdd-search-fields" to appear
    When I clear and type "zz-no-match" into "input[placeholder='Search...']"
    Then I wait up to "5s" for text "bdd-search-fields" to disappear
    When I clear and type "proj-77" into "input[placeholder='Search...']"
    Then I wait for text "bdd-search-fields" to appear
    When I clear and type "zz-no-match" into "input[placeholder='Search...']"
    Then I wait up to "5s" for text "bdd-search-fields" to disappear
    When I clear and type "main" into "input[placeholder='Search...']"
    Then I wait for text "bdd-search-fields" to appear

  @sidebar-search-id
  Scenario: The search finds a channel and a thread by ID
    Given I set up a test channel via API for git repo "bdd-search-id"
    And I create a thread "search-id-thread" under the current channel via API
    And I open the app in a browser
    And I wait for text "search-id-thread" to appear

    When I type "zz-no-match" into "input[placeholder='Search...']"
    Then I wait up to "5s" for text "bdd-search-id" to disappear
    When I clear and type "{channel_id}" into "input[placeholder='Search...']"
    Then I wait for text "bdd-search-id" to appear

    When I clear and type "zz-no-match" into "input[placeholder='Search...']"
    Then I wait up to "5s" for text "bdd-search-id" to disappear
    When I clear and type "{thread_id}" into "input[placeholder='Search...']"
    Then I wait for text "search-id-thread" to appear
    # Under the channel it's in.
    And the page should contain text "bdd-search-id"
