@frontend @slow @containers-panel
Feature: The Containers panel names each container's session
  A container's card names the channel or thread it belongs to, with the
  channel that's in, and clicking the name opens it.

  Scenario: A thread's container links to the thread
    Given I set up a test channel via API for directory "/tmp/bdd-containers-panel"
    And I create a thread "containers-thread" under the current channel via API
    And I open the app in a browser
    And I wait for text "containers-thread" to appear
    When I click on "containers-thread" in the sidebar
    And I wait for "textarea" to be visible
    And I add a "Chat Terminal" panel
    Then I wait up to "60s" for "button[data-testid^='terminal-continue-docker-agent-']" to be visible

    # Away from the thread, so the link has somewhere to go.
    When I click on "bdd-containers-panel" in the sidebar
    Then I wait up to "10s" for "button[data-testid^='terminal-continue-docker-agent-']" to disappear
    When I click on "Containers" in the sidebar
    Then I wait for "[data-testid='container-session']" to be visible
    And the element "[data-testid='container-session']" should contain text "containers-thread"
    And the element "[data-testid='container-session']" should contain text "in bdd-containers-panel"
    And the element "[data-testid='container-session'] [data-testid='session-kind-thread']" should be visible

    When I click on "[data-testid='container-session']"
    Then I wait up to "10s" for "[data-testid='container-session']" to disappear
    And I wait up to "20s" for "button[data-testid^='terminal-continue-docker-agent-']" to be visible
