@frontend @rewind
Feature: Rewind the conversation to a message
  Hovering a chat message shows ↺ rewind. After a confirm in the app, the
  channel's next run goes on from that message: the channel moves to a copy
  of its session cut there, and a divider in the chat names the session it
  left, which stays as it was.

  Background:
    Given I set up a test channel via API for git repo "bdd-rewind"
    And the current channel has a finished turn "plan the release" replying "Here is the plan." in session "bdd-rewind-sess"
    And the current channel is on session "bdd-rewind-sess", whose transcript holds its turns and then "ship it" replying "Shipped."
    And I open the app in a browser
    And I wait for text "bdd-rewind" to appear
    When I click on "bdd-rewind" in the sidebar
    And I wait for "textarea" to be visible

  Scenario: Cancelling the confirm leaves the conversation as it was
    When I hover over the element with text "Here is the plan."
    And I click on "[data-msg-uuid]:not([data-is-user]) [data-testid='rewind-message-btn']"
    Then I wait for "[data-testid='confirm-dialog']" to be visible
    And the element "[data-testid='confirm-dialog']" should contain text "Rewind the conversation to this reply?"
    When I click on "[data-testid='confirm-dialog-cancel']"
    Then I wait for text "Rewind the conversation to this reply?" to disappear
    And the element "[data-testid='rewind-marker']" should not exist
    And the current channel is still on session "bdd-rewind-sess"

  Scenario: Rewinding to a reply moves the channel to a copy cut there
    When I hover over the element with text "Here is the plan."
    And I click on "[data-msg-uuid]:not([data-is-user]) [data-testid='rewind-message-btn']"
    And I wait for "[data-testid='confirm-dialog']" to be visible
    And I click on "[data-testid='confirm-dialog-ok']"
    Then I wait for "[data-testid='rewind-marker']" to be visible
    And the element "[data-testid='rewind-marker']" should contain text "Rewound to an earlier message"
    And the element "[data-testid='rewind-old-session']" should contain text "bdd-rewind-sess"
    And the current channel is on a new session, cut at the last seeded reply
