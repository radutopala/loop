@backend @lsp
Feature: Code intelligence configuration
  A project's config turns the editor's language servers off, all of them or
  one language at a time. The status endpoint reports a language turned off
  as disabled, and the language server socket refuses it.

  Scenario: A project turns one language's server off, then all of them
    Given I set up a test channel via API for directory "/tmp/bdd-lsp-config"
    When I send a GET request to "/api/channels/{channel_id}/editor-config"
    Then the response status should be 200
    And the response JSON "code_intelligence" should be "true"
    And the response JSON "code_intelligence_from" should be "default"

    When I save the project config via API with:
      """
      {"editor": {"language_servers": {"rust": false}}}
      """
    And I send a GET request to "/api/channels/{channel_id}/lsp/status"
    Then the response status should be 200
    And the response JSON "languages.rust" should be "disabled"
    And the response JSON "languages.go" should be "unknown"
    And the response JSON "languages.blood" should be "unknown"
    When I send a GET request to "/api/channels/{channel_id}/lsp?language=rust"
    Then the response status should be 403

    When I save the project config via API with:
      """
      {"editor": {"code_intelligence": false}}
      """
    And I send a GET request to "/api/channels/{channel_id}/editor-config"
    Then the response JSON "code_intelligence" should be "false"
    And the response JSON "code_intelligence_from" should be "project"
    When I send a GET request to "/api/channels/{channel_id}/lsp/status"
    Then the response JSON "languages.go" should be "disabled"
    And the response JSON "languages.blood" should be "disabled"
    And the response JSON "languages.python" should be "disabled"
    And the response JSON "languages.rust" should be "disabled"
    When I send a GET request to "/api/channels/{channel_id}/lsp?language=go"
    Then the response status should be 403

    When I send a GET request to "/api/channels/{channel_id}/lsp?language=cobol"
    Then the response status should be 400
