import SwiftUI

@main
struct MulticaApp: App {
  @State private var session = Session()
  @Environment(\.scenePhase) private var phase
  var body: some Scene {
    WindowGroup {
      Group {
        if session.loading {
          ProgressView()
        } else if let workspace = session.selected {
          Home(workspace: workspace).id(workspace.space.id)
        } else if session.user != nil || session.problem != nil {
          NavigationStack { SpaceList() }
        } else {
          SignIn()
        }
      }
      .environment(session)
      .task { await session.restore() }
      .simultaneousGesture(
        TapGesture().onEnded {
          Task { await session.refreshToken() }
        }
      )
      .onChange(of: phase) { _, new in
        if new == .active {
          Task { await session.refreshToken() }
        } else {
          session.selected?.persist()
        }
      }
    }
  }
}

struct Avatar: View {
  let actor: Actor?
  var size: CGFloat = 34
  var body: some View {
    ZStack {
      Circle().fill(Color.accentColor.opacity(0.10))
      if let icon = actor?.icon, icon.hasPrefix("emoji:") {
        Text(String(icon.dropFirst(6).prefix(1))).font(.system(size: size * 0.57))
      } else if let actor, actor.type == "member" {
        Text(String(actor.name.prefix(1)).uppercased()).font(
          .system(size: size * 0.45, weight: .medium))
      } else {
        Image(systemName: actor?.glyph ?? "person").font(.system(size: size * 0.5))
      }
    }.frame(width: size, height: size).foregroundStyle(.tint).accessibilityHidden(true)
  }
}

struct SignIn: View {
  @Environment(Session.self) private var session
  @State private var email = ""
  @State private var code = ""
  @State private var sent = false
  @State private var busy = false
  @State private var problem: String?
  @State private var seconds = 0
  @FocusState private var focus: Bool
  var body: some View {
    NavigationStack {
      ScrollView {
        VStack(alignment: .leading, spacing: 20) {
          Image("Brand").resizable().frame(width: 54, height: 54).clipShape(.rect(cornerRadius: 14))
          Text(sent ? tr("Check your email", "查看邮箱") : tr("Sign in to Multica", "登录 Multica")).font(
            .largeTitle.bold())
          if sent {
            Text(tr("Enter the 6-digit code sent to ", "输入已发送至以下邮箱的 6 位验证码\n") + email)
              .foregroundStyle(.secondary)
            TextField("000000", text: $code).textContentType(.oneTimeCode).keyboardType(.numberPad)
              .font(.title.monospacedDigit()).tracking(6)
              .onChange(of: code) { _, v in
                code = String(v.filter { $0.isASCII && $0.isNumber }.prefix(6))
              }
              .focused($focus).accessibilityIdentifier("code").field()
          } else {
            TextField(tr("Email", "邮箱地址"), text: $email).keyboardType(.emailAddress)
              .autocorrectionDisabled().textInputAutocapitalization(.never)
              .textContentType(.emailAddress).accessibilityIdentifier("email").field()
          }
          if let problem { Text(problem).foregroundStyle(.red) }
          Button {
            submit(!sent)
          } label: {
            Text(sent ? tr("Sign in", "登录") : tr("Send code", "发送验证码")).frame(
              maxWidth: .infinity, minHeight: 38)
          }.buttonStyle(.borderedProminent).tint(.primary).foregroundStyle(
            Color(uiColor: .systemBackground)
          )
          .buttonBorderShape(.capsule).disabled(
            busy || (sent ? code.count != 6 : !email.contains("@"))
          ).accessibilityIdentifier("login")
          if busy { ProgressView() }
          if sent {
            Button(
              seconds > 0
                ? tr("Resend in \(seconds)s", "\(seconds) 秒后可重发") : tr("Resend code", "重新发送")
            ) { submit(true) }
            .disabled(seconds > 0 || busy)
          }
        }.padding(26).padding(.top, 58)
      }.toolbar {
        if sent {
          ToolbarItem(placement: .topBarLeading) {
            Button(tr("Change email", "更换邮箱")) {
              sent = false
              code = ""
              problem = nil
            }.disabled(busy)
          }
        }
      }
    }.task(id: seconds) {
      if seconds > 0 {
        try? await Task.sleep(for: .seconds(1))
        if !Task.isCancelled { seconds -= 1 }
      }
    }
  }
  func submit(_ send: Bool) {
    busy = true
    problem = nil
    Task {
      defer { busy = false }
      do {
        if send {
          try await Client().write("/auth/send-code", ["email": email.clean])
          code = ""
          sent = true
          seconds = 60
          focus = true
        } else {
          try await session.login(email.clean, code)
        }
      } catch {
        problem =
          send || error.unclear
          ? error.feedback : tr("Check your code and try again.", "验证码不正确或已过期，请重试。")
      }
    }
  }
}
extension View {
  func field() -> some View {
    padding(.horizontal, 16).frame(minHeight: 56).background(
      Color(uiColor: .secondarySystemBackground), in: .rect(cornerRadius: 16))
  }
}

struct SpaceList: View {
  @Environment(Session.self) private var session
  @Environment(\.dismiss) private var dismiss
  @State private var confirm = false
  var body: some View {
    List {
      if let problem = session.problem { Text(problem).foregroundStyle(.red) }
      if session.spaces.isEmpty {
        Button(tr("Refresh workspaces", "刷新工作区")) { Task { await session.loadSpaces() } }
      }
      ForEach(session.spaces) { space in
        Button {
          if session.selected != nil { dismiss() }
          session.select(space)
        } label: {
          HStack {
            Image("Brand").resizable().frame(width: 26, height: 26).clipShape(
              .rect(cornerRadius: 6))
            Text(space.name).foregroundStyle(.primary)
            Spacer()
            if space.id == session.selected?.space.id { Image(systemName: "checkmark") }
          }.padding(.vertical, 5)
        }.accessibilityIdentifier("workspace-" + (space.slug ?? space.id))
      }
      Section {
        Button(tr("Sign out", "退出登录"), role: .destructive) { confirm = true }
          .accessibilityIdentifier("logout")
      } header: {
        Text(session.user?.email ?? "")
      }
    }.navigationTitle(tr("Workspaces", "工作区")).navigationBarTitleDisplayMode(.inline)
      .alert(tr("Sign out and clear local drafts?", "退出登录并清除此设备上的草稿？"), isPresented: $confirm) {
        Button(tr("Sign out", "退出登录"), role: .destructive) { session.logout() }
        Button(tr("Cancel", "取消"), role: .cancel) {}
      }
  }
}

struct PickerList: View {
  let workspace: Workspace
  let selecting: Bool
  let picked: Actor?
  let choose: (Actor?) -> Void
  @State private var search = ""
  @Environment(\.dismiss) private var dismiss
  var body: some View {
    NavigationStack {
      List {
        if selecting && search.isEmpty {
          Button(tr("Unassigned", "未指派"), systemImage: "person") {
            choose(nil)
            dismiss()
          }
        }
        ForEach(["agent", "squad", "member"], id: \.self) { type in
          let entries = workspace.choices.filter {
            $0.type == type && (selecting || type != "squad")
              && (search.isEmpty || $0.name.localizedCaseInsensitiveContains(search))
          }
          if !entries.isEmpty {
            Section(
              type == "agent"
                ? tr("Agents", "智能体") : type == "squad" ? tr("Squads", "小队") : tr("Members", "成员")
            ) {
              ForEach(entries) { entry in
                Button {
                  choose(entry)
                  dismiss()
                } label: {
                  HStack {
                    Avatar(actor: entry)
                    Text(entry.name).foregroundStyle(.primary)
                    Spacer()
                    if picked?.id == entry.id { Image(systemName: "checkmark") }
                  }.padding(.vertical, 3)
                }.accessibilityIdentifier("pick-" + entry.name)
              }
            }
          }
        }
      }.listStyle(.plain).searchable(text: $search)
        .navigationTitle(selecting ? tr("Assignee", "负责人") : tr("Mention", "提及"))
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
          ToolbarItem(placement: .cancellationAction) { Button(tr("Close", "关闭")) { dismiss() } }
        }
    }
  }
}
