// The web compiler folds reads at the use site; other platforms leave this unset.
declare global {
  var MULTICA_PERSONAL_BUILD: boolean | undefined;
}
export {};
