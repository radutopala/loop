@frontend @slow @tool-images
Feature: Images in tool results
  An image a tool returned, such as a screenshot, shows as a thumbnail beneath
  the call, and opens larger on a click. One the daemon no longer has leaves
  the result's text.

  Scenario: A screenshot shows beneath the call and opens larger
    Given I set up a test channel via API for directory "/tmp/bdd-tool-images"
    And the channel has a saved tool image "0123456789abcdef0123456789abcdef.png"
    And I open the app in a browser
    And I wait for text "bdd-tool-images" to appear
    When I click on "bdd-tool-images" in the sidebar
    Then I wait for "textarea" to be visible

    When I inject an agent.status running event
    And I inject a "tool.use" event for the channel with data:
      """
      {"tool_use_id":"bdd-shot","tool_name":"screenshot","input":"home page"}
      """
    And I inject a "tool.result" event for the channel with data:
      """
      {"tool_use_id":"bdd-shot","output":"[Image: source: /tmp/home.png]","images":["0123456789abcdef0123456789abcdef.png"]}
      """
    Then I wait for "[data-testid='tool-image'] img" to be visible
    And I wait for text "[Image: source: /tmp/home.png]" to disappear

    When I click on "[data-testid='tool-image']"
    Then I wait for "[data-testid='tool-image-viewer'] img" to be visible
    When I press Escape
    Then I wait up to "5s" for "[data-testid='tool-image-viewer']" to disappear

    When I inject a "tool.use" event for the channel with data:
      """
      {"tool_use_id":"bdd-old","tool_name":"screenshot","input":"old page"}
      """
    And I inject a "tool.result" event for the channel with data:
      """
      {"tool_use_id":"bdd-old","output":"[Image: source: /tmp/old.png]","images":["ffffffffffffffffffffffffffffffff.png"]}
      """
    Then I wait for text "[Image: source: /tmp/old.png]" to appear
