import { Button, Result } from "antd";
import { Component, type ErrorInfo, type ReactNode } from "react";
import i18n from "../i18n";

type Props = { children: ReactNode };
type State = { error: Error | null };

export default class ErrorBoundary extends Component<Props, State> {
  state: State = { error: null };

  static getDerivedStateFromError(error: Error): State {
    return { error };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error("Console render error", error, info.componentStack);
  }

  handleReset = () => {
    this.setState({ error: null });
    window.location.assign("/console/");
  };

  render() {
    if (this.state.error) {
      return (
        <div className="flex min-h-screen items-center justify-center bg-sky-bg p-4">
          <Result
            status="error"
            title={i18n.t("error.title")}
            subTitle={i18n.t("error.subtitle")}
            extra={
              <Button type="primary" onClick={this.handleReset}>
                {i18n.t("error.back")}
              </Button>
            }
          />
        </div>
      );
    }
    return this.props.children;
  }
}
