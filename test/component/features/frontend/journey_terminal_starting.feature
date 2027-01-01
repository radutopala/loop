@frontend @slow @terminal-starting
Feature: Leaving a shell that is still starting
  A Docker shell takes a while to come up when its container has to start
  first. Switching to another channel meanwhile and coming back shows that same
  shell, with the command typed into it.

  Scenario: A command typed while the Docker shell starts survives a channel switch
    Given I set up a test channel via API for directory "/tmp/bdd-term-elsewhere"
    And I set up a test channel via API for directory "/tmp/bdd-term-starting"
    And I open the app in a browser
    And I wait for text "bdd-term-elsewhere" to appear
    And I wait for text "bdd-term-starting" to appear
    When I click on "bdd-term-starting" in the sidebar
    Then I wait for "textarea" to be visible

    When I add a "Docker Shell" panel
    And I run "echo same-shell-$((40+2))" in the Docker Shell pane
    And I click on "bdd-term-elsewhere" in the sidebar
    Then I wait up to "15s" for "[data-testid='docker-shell-pane']" to disappear

    # The sum is only in the command's output, so a new shell can't show it.
    When I click on "bdd-term-starting" in the sidebar
    Then I wait up to "60s" for text "same-shell-42" to appear
