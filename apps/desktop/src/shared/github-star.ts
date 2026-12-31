export const GITHUB_STAR_CHECK_CHANNEL = "github-star:check";
export const GITHUB_STAR_STAR_CHANNEL = "github-star:star";

export type GithubStarStatus = "starred" | "not_starred" | "unavailable";

export interface GithubStarCheckResult {
  status: GithubStarStatus;
}

export interface GithubStarActionResult {
  ok: boolean;
}
