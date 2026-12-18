import { Component, type ReactNode } from "react";
import { useTheme } from "../../ThemeContext";

interface PanelErrorBoundaryProps {
  /** The pane's name, for the message. */
  label: string;
  /** A change here (another channel, say) clears the error and renders again. */
  resetKey?: string;
  children: ReactNode;
}

interface PanelErrorBoundaryState {
  error: Error | null;
  resetKey?: string;
}

/**
 * Keeps a pane that throws while rendering to its own pane: it shows the
 * error and a retry there, and the rest of the window carries on.
 */
export class PanelErrorBoundary extends Component<PanelErrorBoundaryProps, PanelErrorBoundaryState> {
  state: PanelErrorBoundaryState = { error: null, resetKey: this.props.resetKey };

  static getDerivedStateFromError(error: Error): Partial<PanelErrorBoundaryState> {
    return { error };
  }

  static getDerivedStateFromProps(props: PanelErrorBoundaryProps, state: PanelErrorBoundaryState): Partial<PanelErrorBoundaryState> | null {
    return props.resetKey === state.resetKey ? null : { error: null, resetKey: props.resetKey };
  }

  render() {
    const { error } = this.state;
    if (!error) return this.props.children;
    return <PanelError label={this.props.label} error={error} onRetry={() => this.setState({ error: null })} />;
  }
}

function PanelError({ label, error, onRetry }: { label: string; error: Error; onRetry: () => void }) {
  const { colors } = useTheme();
  return (
    <div role="alert" style={{ flex: 1, display: "flex", flexDirection: "column", gap: 8, padding: 16, minHeight: 0, overflow: "auto", color: colors.text, fontSize: 13 }}>
      <div style={{ fontWeight: 600 }}>The {label} pane ran into an error.</div>
      <pre style={{ margin: 0, whiteSpace: "pre-wrap", wordBreak: "break-word", color: colors.error, fontSize: 12 }}>{error.message}</pre>
      <div>
        <button
          type="button"
          onClick={onRetry}
          style={{ background: colors.surface, color: colors.text, border: `1px solid ${colors.border}`, borderRadius: 4, padding: "4px 10px", cursor: "pointer", fontSize: 12 }}
        >
          Try again
        </button>
      </div>
    </div>
  );
}
