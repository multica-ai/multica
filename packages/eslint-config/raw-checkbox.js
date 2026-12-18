// Product checkboxes use the design-system Checkbox primitive so focus rings,
// indeterminate styling, hit targets and theme tokens stay consistent. A bare
// `<input type="checkbox">` falls back to browser-native chrome.
//
// Exported for `no-restricted-syntax`, whose options flat config replaces
// wholesale: a package that sets its own entries must list this one again.

export const NO_RAW_CHECKBOX = {
  selector: [
    "JSXOpeningElement[name.name='input']:has(JSXAttribute[name.name='type'][value.value='checkbox'])",
    "JSXOpeningElement[name.name='input']:has(JSXAttribute[name.name='type'] > JSXExpressionContainer > Literal[value='checkbox'])",
    "JSXOpeningElement[name.name='input']:has(JSXAttribute[name.name='type'] > JSXExpressionContainer > TemplateLiteral[expressions.length=0] > TemplateElement[value.raw='checkbox'])",
  ].join(", "),
  message:
    "Use Checkbox from @multica/ui/components/ui/checkbox instead of a bare <input type=\"checkbox\">.",
};
