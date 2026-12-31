export {
  forgetLocalSearchIndex,
  getLocalSearchIndex,
  isLocalSearchReady,
  resolveSearchIssue,
  searchDocs,
  searchIssues,
  searchIssuesLite,
  searchProjects,
  searchProjectsLite,
  wipeLocalSearchIndex,
} from "./instance";
export type {
  IssueSearchParams,
  ProjectSearchParams,
  SearchIssueLite,
  SearchIssuesLiteResponse,
  SearchProjectLite,
  SearchProjectsLiteResponse,
  SearchScope,
} from "./engine";
export { useLocalSearchIndexSync } from "./hooks";
export { readRecentIssue, rememberRecentIssue, forgetRecentIssue, type HistoryScope } from "./recent-issues";
