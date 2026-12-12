import ImageIO
import SwiftUI

extension String {
  var cleaned: String {
    replacingOccurrences(
      of: #"\[([^\]]+)\]\(mention://[^)]+\)"#, with: "$1", options: .regularExpression)
  }
}

struct Photos: View {
  let items: [Attachment]?
  let api: Client
  var body: some View {
    ForEach(items ?? []) { item in
      if item.preview {
        Photo(item: item, api: api)
      } else {
        Label(item.filename ?? tr("Attachment", "附件"), systemImage: "paperclip").font(.footnote)
          .foregroundStyle(.secondary)
      }
    }
  }
}
private struct Photo: View {
  let item: Attachment
  let api: Client
  @State private var image: UIImage?
  @State private var expanded = false
  @State private var failed = false
  @State private var zoom = false
  var body: some View {
    Group {
      if let image {
        Button {
          expanded = true
        } label: {
          Image(uiImage: image).resizable().scaledToFit().frame(maxWidth: .infinity)
        }.accessibilityLabel(item.filename ?? tr("Preview", "查看图片")).accessibilityIdentifier(
          "photo"
        )
        .fullScreenCover(isPresented: $expanded) {
          NavigationStack {
            GeometryReader { geo in
              ScrollView([.horizontal, .vertical]) {
                Image(uiImage: image).resizable().scaledToFit().frame(
                  width: geo.size.width * (zoom ? 2 : 1)
                )
                .frame(minHeight: geo.size.height).onTapGesture(count: 2) { zoom.toggle() }
              }
            }.toolbar {
              ToolbarItem(placement: .confirmationAction) {
                Button(tr("Done", "完成")) {
                  expanded = false
                  zoom = false
                }.accessibilityIdentifier("closePhoto")
              }
            }
          }
        }
      } else if failed {
        Image(systemName: "photo.badge.exclamationmark")
      } else {
        ProgressView()
      }
    }.frame(maxWidth: .infinity).frame(height: 155).background(
      Color.secondary.opacity(0.07), in: .rect(cornerRadius: 14)
    ).clipped()
      .task(id: item.id) {
        do {
          let (data, _) = try await api.fetch(api.request("/api/attachments/\(item.id)/download"))
          guard data.count <= 12_000_000,
            let source = CGImageSourceCreateWithData(data as CFData, nil),
            let result = CGImageSourceCreateThumbnailAtIndex(
              source, 0,
              [
                kCGImageSourceCreateThumbnailFromImageAlways: true,
                kCGImageSourceCreateThumbnailWithTransform: true,
                kCGImageSourceThumbnailMaxPixelSize: 1800,
              ] as CFDictionary)
          else {
            failed = true
            return
          }
          image = UIImage(cgImage: result)
        } catch { if !Task.isCancelled { failed = true } }
      }
  }
}

struct Detail: View {
  @Bindable var model: Discussion
  @State private var mention = false
  @State private var replyFocus = false
  @State private var bottom = true
  @Environment(\.scenePhase) private var phase
  @Environment(\.dismiss) private var dismiss
  var workspace: Workspace { model.workspace }
  var body: some View {
    Group {
      if model.revoked {
        ContentUnavailableView(tr("Issue unavailable", "任务不存在或无权查看"), systemImage: "lock")
      } else if let id = model.selected {
        RunView(model: model, task: id).id(id)
      } else if model.history {
        RunList(model: model)
      } else if let issue = model.issue {
        discussion(issue)
      } else if model.offline {
        Color.clear
      } else {
        ProgressView()
      }
    }
    .safeAreaInset(edge: .top, spacing: 0) {
      if model.offline {
        Button {
          Task { await model.refresh() }
        } label: {
          Label(tr("Sync interrupted · Retry", "同步中断，点按重连"), systemImage: "wifi.slash")
        }.font(.footnote).padding(9).accessibilityIdentifier("reconnect")
      }
    }
    .navigationBarBackButtonHidden(model.selected != nil || model.history || model.busy)
    .navigationTitle(
      model.history && model.selected == nil
        ? tr("Run history", "执行记录") : model.issue?.identifier ?? ""
    )
    .navigationBarTitleDisplayMode(.inline)
    .toolbar {
      if model.selected != nil || model.history {
        ToolbarItem(placement: .topBarLeading) {
          Button(tr("Back", "返回"), systemImage: "chevron.left") {
            if model.selected != nil { model.open(nil) } else { model.history = false }
          }.disabled(model.busy).accessibilityIdentifier("back")
        }
      }
      if !model.history || model.selected != nil {
        ToolbarItem(placement: .topBarTrailing) {
          Button {
            model.open(nil)
            model.history = true
          } label: {
            Image(systemName: "clock.arrow.circlepath").overlay(alignment: .topTrailing) {
              if !model.live.isEmpty {
                Circle().fill(.blue).frame(width: 8, height: 8).offset(x: 3, y: -3)
              }
            }
          }.accessibilityLabel(tr("Run history", "执行记录")).accessibilityIdentifier("history")
            .disabled(model.busy)
        }
      }
    }
    .task(id: "\(phase)-\(model.selected ?? "")") {
      guard phase == .active else { return }
      repeat {
        await model.refresh()
        try? await Task.sleep(for: .seconds(model.selected == nil ? 6 : 3))
      } while !Task.isCancelled && !model.revoked && model.workspace.valid
    }
    .onDisappear { workspace.persist() }
  }
  func discussion(_ issue: Issue) -> some View {
    ScrollViewReader { reader in
      ScrollView {
        // Each page is bounded. Use stable layout when jumping to an anchor
        // before the inline images and long replies have finished loading.
        VStack(alignment: .leading, spacing: 20) {
          VStack(alignment: .leading, spacing: 12) {
            Text(issue.title).font(.title.bold()).textSelection(.enabled)
            HStack {
              StatusIcon(issue: issue)
              Text(issue.label)
              if let owner = workspace.actor(issue.assigneeId, issue.assigneeType) {
                Divider().frame(height: 16)
                Avatar(actor: owner, size: 23)
                Text(owner.name)
              }
            }.font(.subheadline)
            if let desc = issue.description?.nonempty {
              Text(desc.cleaned).foregroundStyle(.secondary).textSelection(.enabled)
            }
            Photos(items: issue.attachments, api: model.api)
          }.id("start")
          Divider()
          if model.cursor != nil {
            Button(tr("Earlier discussions", "查看之前的讨论")) { Task { await model.more() } }.disabled(
              model.busy)
          }
          ForEach(model.comments) { comment in commentView(comment).id(comment.id) }
          if !model.runs.isEmpty {
            Divider()
            Button {
              model.history = true
            } label: {
              HStack {
                Text(tr("Run history", "执行记录")).font(.headline).foregroundStyle(.primary)
                Spacer()
                Text(tr("All \(model.runs.count)", "全部 \(model.runs.count) 次"))
                Image(systemName: "chevron.right")
              }
            }.font(.subheadline).disabled(model.busy)
            ForEach(model.live.isEmpty ? Array(model.runs.prefix(1)) : model.live) { run in
              RunLink(model: model, run: run)
            }
          }
          Color.clear.frame(height: 2).id("end")
        }.padding(.horizontal, 21).padding(.vertical, 10)
      }.trackEnd($bottom).scrollDismissesKeyboard(.interactively)
        .onChange(of: model.scrollTo, initial: true) { _, key in
          guard let key else { return }
          Task { @MainActor in
            await Task.yield()
            reader.scrollTo(key, anchor: key == "end" ? .bottom : .center)
            model.scrollTo = nil
          }
        }.overlay(alignment: .bottomTrailing) {
          if !bottom {
            Button(tr("Latest", "回到最新"), systemImage: "arrow.down") {
              reader.scrollTo("end", anchor: .bottom)
            }
            .labelStyle(.iconOnly).buttonStyle(.bordered).buttonBorderShape(.circle).padding()
          }
        }
    }.safeAreaInset(edge: .bottom) {
      VStack(alignment: .leading, spacing: 4) {
        if let message = model.error { Text(message).font(.footnote).foregroundStyle(.red) }
        HStack {
          Image(systemName: "arrow.turn.down.right")
          if let parent = model.parent {
            let name = workspace.actor(parent.authorId, parent.authorType)?.name ?? ""
            Text(tr("Reply to ", "回复 ") + name).fixedSize()
            Text(parent.content.cleaned).lineLimit(1)
          } else if model.reply != nil {
            Text(tr("Original comment removed", "原评论已删除"))
          } else {
            Text(
              model.live.isEmpty
                ? tr("New discussion", "新讨论")
                : tr("New discussion · may start another run", "新讨论 · 可能触发下一轮运行"))
          }
          Spacer(minLength: 0)
          if model.reply != nil {
            Button {
              model.reply = nil
              model.error = nil
            } label: {
              Image(systemName: "xmark").frame(width: 44, height: 44)
            }
            .accessibilityLabel(tr("New discussion", "切回新讨论")).accessibilityIdentifier("clearReply")
            .disabled(model.busy)
          }
        }.font(.footnote).foregroundStyle(.secondary).frame(minHeight: 34)
        if model.draft.locked {
          Text(model.draft.commentBody.cleaned).lineLimit(3)
          Button(
            model.draft.pending == "retry"
              ? tr("Retry with original key", "用原请求重试") : tr("Check receipt", "核对回执")
          ) {
            Task { await model.sendComment() }
          }.disabled(model.busy || model.offline)
        } else {
          if let mentions = model.draft.mentions, !mentions.isEmpty {
            ScrollView(.horizontal) {
              HStack {
                ForEach(mentions) { actor in
                  Button {
                    var d = model.draft
                    d.mentions?.removeAll { $0.id == actor.id }
                    workspace.set(model.target, d)
                  } label: {
                    HStack {
                      Avatar(actor: actor, size: 18)
                      Text("@" + actor.name)
                      Image(systemName: "xmark").font(.caption)
                    }
                  }.buttonStyle(.bordered).buttonBorderShape(.capsule)
                    .accessibilityLabel(tr("Remove mention ", "移除提及 ") + actor.name)
                    .disabled(model.busy)
                }
              }
            }.scrollIndicators(.hidden)
          }
          Composer(
            text: Binding(
              get: { model.draft.text },
              set: { v in
                var d = model.draft
                d.text = v
                workspace.set(model.target, d)
                model.error = nil
              }),
            disabled: model.busy || model.offline || (model.reply != nil && model.parent == nil),
            hint: tr("Write a comment…", "写评论…"), focus: $replyFocus, mention: { mention = true }
          ) {
            Task { await model.sendComment() }
          }.disabled(model.busy)
        }
      }.padding(.horizontal, 19).padding(.bottom, 7).background(.bar)
    }.sheet(isPresented: $mention) {
      PickerList(workspace: workspace, selecting: false, picked: nil) { actor in
        if let actor {
          var d = model.draft
          var mentions = d.mentions ?? []
          if !mentions.contains(where: { $0.id == actor.id }) { mentions.append(actor) }
          d.mentions = mentions
          replyFocus.toggle()
          workspace.set(model.target, d)
        }
      }
    }
  }
  func commentView(_ comment: Comment) -> some View {
    let person = workspace.actor(comment.authorId, comment.authorType)
    return HStack(alignment: .top, spacing: 10) {
      Avatar(actor: person, size: 32)
      VStack(alignment: .leading, spacing: 6) {
        HStack {
          Text(person?.name ?? "").font(.headline)
          if let date = comment.createdAt.timestamp {
            Text(date.formatted(.relative(presentation: .numeric, unitsStyle: .narrow))).font(
              .caption
            ).foregroundStyle(.secondary)
          }
          Spacer()
          if comment.deletedAt == nil {
            Button(tr("Reply", "回复")) {
              model.reply = comment.id
              model.error = nil
              replyFocus.toggle()
            }.font(.subheadline).frame(minWidth: 44, minHeight: 44).padding(.vertical, -6)
              .accessibilityIdentifier("reply-" + comment.id).disabled(model.busy)
          }
        }
        if let parent = comment.parentId,
          let original = model.comments.first(where: { $0.id == parent })
        {
          Text("↳ " + original.content.cleaned).font(.caption).foregroundStyle(.secondary)
            .lineLimit(1)
        }
        Text(comment.deletedAt == nil ? comment.content.cleaned : tr("Deleted", "评论已删除"))
          .lineSpacing(3).textSelection(.enabled)
        Photos(items: comment.attachments, api: model.api)
        ForEach(model.runs.filter { comment.receipt($0.id) != nil && model.available($0) }) { run in
          Button {
            model.open(run.id)
          } label: {
            Text(
              (workspace.actor(run.agentId, "agent")?.name ?? "") + " · "
                + (comment.receipt(run.id)?.label ?? ""))
            Image(systemName: "chevron.right")
          }.font(.footnote).disabled(model.busy)
        }
      }
    }
  }
}

struct Composer: View {
  @Binding var text: String
  let disabled: Bool
  let hint: String
  @Binding var focus: Bool
  var mention: (() -> Void)?
  let send: () -> Void
  @FocusState private var editing: Bool
  var body: some View {
    HStack(spacing: 0) {
      if let mention {
        Button(action: mention) { Image(systemName: "at").frame(width: 44, height: 44) }
          .accessibilityLabel(tr("Mention", "提及")).accessibilityIdentifier("mention")
      }
      TextField(hint, text: $text, axis: .vertical).lineLimit(1...5).focused($editing).padding(
        .leading, mention == nil ? 14 : 0
      )
      .accessibilityIdentifier("composer").onChange(of: focus) { _, _ in editing = true }
      Button(action: send) {
        Image(systemName: "arrow.up.circle.fill").font(.system(size: 34)).frame(
          width: 44, height: 44)
      }.disabled(disabled || text.clean.isEmpty).accessibilityLabel(tr("Send", "发送"))
        .accessibilityIdentifier("send")
    }.padding(4).background(Color(uiColor: .systemBackground), in: .rect(cornerRadius: 26)).shadow(
      color: .black.opacity(0.09), radius: 5
    )
    .overlay(
      RoundedRectangle(cornerRadius: 26).stroke(Color.secondary.opacity(0.17), lineWidth: 0.6))
  }
}

extension View {
  @ViewBuilder func trackEnd(_ pinned: Binding<Bool>) -> some View {
    if #available(iOS 18, *) {
      onScrollGeometryChange(for: Bool.self) { geometry in
        geometry.contentSize.height - geometry.visibleRect.maxY < 48
      } action: { _, value in
        pinned.wrappedValue = value
      }
    } else {
      simultaneousGesture(
        DragGesture(minimumDistance: 12).onEnded { value in
          pinned.wrappedValue = value.translation.height < 0
        })
    }
  }
}
