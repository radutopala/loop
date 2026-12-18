@frontend @fork
Feature: Fork the conversation at a message
  Hovering a chat message shows +fork. It forks the conversation at that
  message into a new thread and opens it: at an agent reply the thread
  continues from the reply, and at a user message from just before it,
  with the message back in the composer. The thread gets its own copy of
  the session, cut at the message, and a divider naming where it came from.
  A message whose place in the session can't be found turns the button red
  with the reason.

  Background:
    Given I set up a test channel via API for git repo "bdd-fork"
    And the current channel has a finished turn "plan the release" replying "Here is the plan." in session "bdd-fork-sess"
    And I open the app in a browser
    And I wait for text "bdd-fork" to appear
    When I click on "bdd-fork" in the sidebar
    And I wait for "textarea" to be visible

  Scenario: +fork on a reply opens a new thread that continues from it
    When I hover over the element with text "Here is the plan."
    And I click on "[data-msg-uuid]:not([data-is-user]) [data-testid='fork-message-btn']"
    Then I wait for text "(fork)" to appear
    # The new thread is open: the source's turn isn't in it (its transcript
    # isn't on disk to import) and its composer is empty.
    And I wait for text "Here is the plan." to disappear
    And the field "textarea" should hold ""
    And I wait for text "Forked from #bdd-git-bdd-fork" to appear

  Scenario: +fork on a reply copies the session, cut at the reply
    Given the current channel is on session "bdd-fork-sess", whose transcript holds its turns and then "ship it" replying "Shipped."
    When I hover over the element with text "Here is the plan."
    And I click on "[data-msg-uuid]:not([data-is-user]) [data-testid='fork-message-btn']"
    Then I wait for "[data-testid='fork-marker']" to be visible
    And the element "[data-testid='fork-marker']" should contain text "Forked from #bdd-git-bdd-fork"
    And the element "[data-testid='fork-origin-session']" should contain text "bdd-fork-sess"
    # The fork's history is imported from its copy, which ends at the reply.
    And I wait for text "Here is the plan." to appear
    And the page should not contain text "Shipped."
    And the current channel's fork is on a session of its own, cut at the last seeded reply

  Scenario: +fork on a prompt whose transcript is gone says why it failed
    When I hover over the element with text "plan the release"
    And I click on "[data-msg-uuid][data-is-user='true'] [data-testid='fork-message-btn']"
    Then I wait for "[data-testid='fork-message-btn'][data-state='error']" to be visible
    And the element "[data-testid='fork-message-btn'][data-state='error']" should contain text "Fork failed"
    And the page should not contain text "(fork)"
