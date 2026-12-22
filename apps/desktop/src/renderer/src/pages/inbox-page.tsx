import type { ComponentProps } from "react";
import { InboxPage as SharedInboxPage } from "@multica/views/inbox";
import { IssueDetail } from "@multica/views/issues/components";
import { IssueBrowserFrame } from "./issue-detail-page";

function renderIssueDetail(props: ComponentProps<typeof IssueDetail>) {
  return <IssueBrowserFrame key={props.issueId} routeId={props.issueId}>
    {(onOpenBrowser) => <IssueDetail {...props} onOpenBrowser={onOpenBrowser} />}
  </IssueBrowserFrame>;
}

export function InboxPage() {
  return <SharedInboxPage renderIssueDetail={renderIssueDetail} />;
}
