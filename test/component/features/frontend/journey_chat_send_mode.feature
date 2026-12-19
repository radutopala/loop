@frontend @send-mode
Feature: Composer send modes
  The chip beside the send button picks how a message sent during a run is
  delivered: queued behind the run, added to its running turn, or steering it.
  The choice is kept across reloads, and a lone ⌘ (Ctrl) tap in the
  composer cycles through the modes.

  # The mode is kept in the global config, which every scenario's daemon
  # shares; each scenario starts from Queue.
  Background:
    Given the composer's send mode is unset

  Scenario: Pick the Add send mode
    Given I set up a test channel via API for git repo "bdd-send-mode"
    And I open the app in a browser
    And I wait for text "bdd-send-mode" to appear
    When I click on "bdd-send-mode" in the sidebar
    And I wait for "textarea" to be visible
    Then the element "[data-testid='send-mode-chip']" should contain text "QUEUE"

    When I click on "[data-testid='send-mode-chip']"
    And I wait for "[data-testid='send-mode-add']" to be visible
    And I click on "[data-testid='send-mode-add']"
    Then the element "[data-testid='send-mode-chip']" should contain text "ADD"
    And the element "[data-testid='send-mode-add']" should not exist

    When I open the app in a browser
    And I wait for text "bdd-send-mode" to appear
    And I click on "bdd-send-mode" in the sidebar
    And I wait for "textarea" to be visible
    Then the element "[data-testid='send-mode-chip']" should contain text "ADD"

  Scenario: A lone modifier tap cycles the send modes
    Given I set up a test channel via API for git repo "bdd-send-cycle"
    And I open the app in a browser
    And I wait for text "bdd-send-cycle" to appear
    When I click on "bdd-send-cycle" in the sidebar
    And I wait for "textarea" to be visible
    And I click on "textarea"
    Then the element "[data-testid='send-mode-chip']" should contain text "QUEUE"
    When I tap the send mode cycle key
    Then the element "[data-testid='send-mode-chip']" should contain text "ADD"
    When I tap the send mode cycle key
    Then the element "[data-testid='send-mode-chip']" should contain text "STEER"
    When I tap the send mode cycle key
    Then the element "[data-testid='send-mode-chip']" should contain text "QUEUE"

  @add-to-turn
  Scenario: A message added to the running turn shows as adding until taken in
    Given I set up a test channel via API for git repo "bdd-send-adding"
    And the current channel has "read this mid-turn" added to its running turn
    And I open the app in a browser
    And I wait for text "bdd-send-adding" to appear
    When I click on "bdd-send-adding" in the sidebar
    And I wait for "textarea" to be visible
    And I inject an agent.status running event
    And I wait for "[data-testid='queued-toggle']" to be visible
    And the element "[data-testid='queued-toggle']" should contain text "1 adding"
    And the element "[data-testid='queued-toggle']" should not contain text "queued"
    And I click on "[data-testid='queued-toggle']"
    And I wait for "[data-testid='queued-adding']" to be visible
    Then the element "[data-testid='queued-row'][data-adding='true']" should contain text "read this mid-turn"
    And I wait for "[data-testid='queued-row'][data-adding='true'] [data-testid='queued-edit']" to be visible
    And the page should contain text "adding…"

    When the agent takes in the added message
    Then I wait up to "5s" for "[data-testid='queued-toggle']" to disappear
    And I wait up to "5s" for text "adding…" to disappear
    And the page should contain text "read this mid-turn"

  @add-to-turn
  Scenario: Editing an added message ends when the agent takes it in first
    Given I set up a test channel via API for git repo "bdd-send-adding-edit"
    And the current channel has "read this mid-turn" added to its running turn
    And I open the app in a browser
    And I wait for text "bdd-send-adding-edit" to appear
    When I click on "bdd-send-adding-edit" in the sidebar
    And I wait for "textarea" to be visible
    And I inject an agent.status running event
    And I wait for "[data-testid='queued-toggle']" to be visible
    And I click on "[data-testid='queued-toggle']"
    And I wait for "[data-testid='queued-edit']" to be visible
    When I click on "[data-testid='queued-edit']"
    Then I wait for "[data-testid='queued-edit-banner']" to be visible
    And the field "textarea" should hold "read this mid-turn"

    When I clear and type "read this instead" into "textarea"
    And the agent takes in the added message
    Then I wait for "[data-testid='queued-edit-notice']" to be visible
    And the element "[data-testid='queued-edit-notice']" should contain text "left the queue"
    And the field "textarea" should hold "read this instead"

  @add-to-turn
  Scenario: A quick reply to an added message shows under it with its time, also after a reload
    Given I set up a test channel via API for git repo "bdd-send-quick-reply"
    And the current channel has "how far along are you?" added to its running turn
    And I open the app in a browser
    And I wait for text "bdd-send-quick-reply" to appear
    When I click on "bdd-send-quick-reply" in the sidebar
    And I wait for "textarea" to be visible
    And I inject an agent.status running event
    And I wait for text "adding…" to appear
    Then the element "[data-testid='quick-reply']" should not exist

    When Claude Code gives the added message the quick reply "Halfway, tests are next."
    Then I wait for "[data-testid='quick-reply']" to be visible
    And the element "[data-testid='quick-reply']" should contain text "Quick reply"
    And the element "[data-testid='quick-reply']" should contain text "Halfway, tests are next."
    And I wait for "[data-testid='quick-reply-time']" to be visible

    # A later quick reply, after the agent took the message in, replaces it.
    When the agent takes in the added message
    And I wait up to "5s" for text "adding…" to disappear
    And Claude Code gives the added message the quick reply "Almost done."
    Then I wait for text "Almost done." to appear
    And the element "[data-testid='quick-reply']" should not contain text "Halfway"

    When I open the app in a browser
    And I wait for text "bdd-send-quick-reply" to appear
    And I click on "bdd-send-quick-reply" in the sidebar
    And I wait for "[data-testid='quick-reply']" to be visible
    Then the element "[data-testid='quick-reply']" should contain text "Almost done."
    # The time it arrived is kept with it.
    And I wait for "[data-testid='quick-reply-time']" to be visible

  @add-to-turn
  Scenario: A message added to the running turn can be steered until taken in
    Given I set up a test channel via API for git repo "bdd-send-steer-added"
    And the current channel has "read this now" added to its running turn
    And I open the app in a browser
    And I wait for text "bdd-send-steer-added" to appear
    When I click on "bdd-send-steer-added" in the sidebar
    And I wait for "textarea" to be visible
    And I inject an agent.status running event
    And I wait for "[data-testid='queued-toggle']" to be visible
    And I click on "[data-testid='queued-toggle']"
    And I wait for "[data-testid='queued-row'][data-adding='true'] [data-testid='queued-steer']" to be visible
    And I click on "[data-testid='queued-steer']"
    Then I wait for "[data-testid='queued-steer'][data-steered='true']:disabled" to be visible
    And the element "[data-testid='queued-row'][data-adding='true']" should contain text "adding…"

    When the agent takes in the added message
    Then I wait up to "5s" for "[data-testid='queued-toggle']" to disappear
    And the page should contain text "read this now"

  @add-to-turn
  Scenario: Steering one added message marks them all, as the agent reads them all
    Given I set up a test channel via API for git repo "bdd-send-steer-all"
    And the current channel has "first added" added to its running turn
    And the current channel has "second added" added to its running turn
    # A delayed message stays queued without an agent ever picking it up.
    And I send a POST request to "/api/messages" with body:
      """
      {"channel_id":"{channel_id}","content":"only queued","delay_seconds":3600}
      """
    And I open the app in a browser
    And I wait for text "bdd-send-steer-all" to appear
    When I click on "bdd-send-steer-all" in the sidebar
    And I wait for "textarea" to be visible
    And I inject an agent.status running event
    And I wait for "[data-testid='queued-toggle']" to be visible
    And I click on "[data-testid='queued-toggle']"
    And I wait for "[data-testid='queued-row'][data-adding='true'] [data-testid='queued-steer']" to be visible
    And I click on "[data-testid='queued-row'][data-adding='true'] [data-testid='queued-steer']"
    Then I wait for "[data-testid='queued-row'][data-adding='true'] [data-testid='queued-steer'][data-steered='true']:disabled" to be visible
    And the element "[data-testid='queued-row'][data-adding='true'] [data-testid='queued-steer']:not([data-steered='true'])" should not exist
    And the element "[data-testid='queued-row']:not([data-adding='true']) [data-testid='queued-steer'][data-steered='true']" should not exist
