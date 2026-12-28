import type { IssueWindowContext } from "../../../shared/issue-window";
import { EntityWindow } from "./entity-window";

export function IssueWindow({ context }: { context: IssueWindowContext }) {
  return <EntityWindow context={context} />;
}
