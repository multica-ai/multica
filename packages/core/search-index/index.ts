export {
  forgetLocalSearchIndex,
  getLocalSearchIndex,
  isLocalSearchReady,
  resolveSearchIssue,
  searchChats,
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
