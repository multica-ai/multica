// Body of WKWebView.callAsyncJavaScript, running against the packaged frontend.
const wait = async (description, test) => {
  for (let i = 0; i < 150; i++) {
    const value = test();
    if (value) return value;
    await new Promise(resolve => setTimeout(resolve, 100));
  }
  throw new Error(`${phase}: ${description} (${location.pathname}); ${document.body.innerText.slice(-750)}`);
};
const match = (selector, re, root = document) => [...root.querySelectorAll(selector)].find(el =>
  el.getClientRects().length && [el.innerText, el.getAttribute("aria-label")].some(s => s && re.test(s.trim())));
const button = (re, root) => match("button", re, root);
const click = async (re, root) => (await wait(String(re), () => {
  const el = button(re, root);
  return el && !el.disabled && el;
})).click();
const visible = text => document.body.innerText.includes(text);
const local = /^(Local folder|本地文件夹)$/i;
if (phase === "create") {
  const newProject = /^(New project|新建项目)$/i;
  await click(newProject);
  const editor = () => document.querySelector('[role=dialog] .title-editor[contenteditable=true]');
  const action = await wait("new project action", () => match('[role=menuitem]', newProject) || editor());
  if (action.getAttribute("role") === "menuitem") action.click();
  const title = await wait("project title", editor);
  title.focus();
  document.execCommand("insertText", false, "Native direct fixture");
  await click(local);
  await click(/^(Choose folder|选择文件夹)/i);
  await wait("selected plain path", () => visible(plain));
  await click(/^(Change folder|更换文件夹)/i);
  await wait("cancel preserves plain path", () => visible(plain) && !button(/^(Change folder|更换文件夹)/i)?.disabled);
  await click(/^(Direct|直接修改)$/i);
  await wait("non-Git worktree disabled", () => match('[role=radio]', /worktree/)?.disabled);
  (await wait("direct mode option", () => match('[role=radio]', /in_place/))).click();
  await wait("mode picker closed", () => !match('[role=radio]', /worktree/));
  await click(new RegExp("^" + plain.split("/").pop() + "$"));
  await click(/^(Create project|创建项目)$/i);
  await wait("new project persisted", () => /\/projects\/[^/]+$/.test(location.pathname));
} else {
  const section = await wait("resources section", () => match("h2", /^(Resources|资源)$/i)?.closest("section"));
  const add = /^(Add|添加)$/i;
  const folder = () => match('[role=menuitem]', /^(Local folder|本地文件夹)/i);
  if (phase === "attach") {
    await click(add, section);
    (await wait("enabled local folder menu", () => {
      const el = folder();
      return el && el.getAttribute("aria-disabled") !== "true" && el;
    })).click();
    await wait("selected Git path", () => visible(repo));
    await wait("Git defaults to isolated worktree", () => match('[role=radio]', /worktree/)?.getAttribute("aria-checked") === "true");
    await click(/^(Add folder|添加文件夹)$/i);
  }
  await wait("saved Git folder", () => section.innerText.includes(repo.split("/").pop()));
  await wait("saved parallel mode", () => button(/^(Parallel|并行运行)$/i, section));
  await click(add, section);
  await wait("duplicate folder blocked", () => folder()?.getAttribute("aria-disabled") === "true");
}
return true;
