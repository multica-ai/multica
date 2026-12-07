export {
  forgetLocalSearchIndex,
  getLocalSearchIndex,
  isLocalSearchReady,
  searchDocs,
  searchIssues,
  searchProjects,
  wipeLocalSearchIndex,
} from "./instance";
export { useLocalSearchIndexSync } from "./hooks";
export {
  listIssueTableFacets,
  listIssueTableGroups,
  listIssueTableRows,
  LocalTableCursorError,
} from "./table";
