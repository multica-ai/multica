package dingtalk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/sync/errgroup"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// DingTalk publishes no inbound media limits; these are the adapter's own.
//
// The shared Router gives one message's ResolveMedia 45 seconds and runs at
// most 8 of them at once, and storage uploads take the whole object in memory.
// Images are fetched two at a time (2 x 10 MiB) and then files, voice messages
// and videos one at a time (1 x 20 MiB), so one message never buffers more
// than 20 MiB and the process-wide worst case stays 8 x 20 MiB. An object
// that declares a larger Content-Length costs no body bytes at all.
//
// When the Router's deadline fires it discards every ref, finished ones
// included, so downloads stop mediaDeadlineReserve earlier and what has been
// fetched is uploaded and returned in time.
const (
	maxImagesPerMessage   = 4
	maxInboundImageBytes  = 10 << 20
	maxInboundFileBytes   = 20 << 20 // file, audio, video
	mediaFetchTimeout     = 30 * time.Second
	mediaFetchConcurrency = 2 // images only
	maxDownloadRedirects  = 3
	mediaDeadlineReserve  = 5 * time.Second
	mediaNoticeTimeout    = 10 * time.Second
)

var allowedImageTypes = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
	"image/gif":  ".gif",
	"image/webp": ".webp",
	"image/bmp":  ".bmp",
}

type mediaResolver struct {
	client  *Client
	decrypt Decrypter
	store   storage.Storage
	ledger  engine.MediaIntentLedger
	logger  *slog.Logger
	fetch   *http.Client
	// reserve is mediaDeadlineReserve; a field so tests can shorten it.
	reserve time.Duration
	// notices counts failure notices still being sent, for DrainMediaNotices.
	notices sync.WaitGroup
}

var (
	_ engine.MediaResolver        = (*mediaResolver)(nil)
	_ engine.MediaAbandonNotifier = (*mediaResolver)(nil)
	_ engine.MediaNoticeDrainer   = (*mediaResolver)(nil)
)

func NewMediaResolver(client *Client, decrypt Decrypter, store storage.Storage, ledger engine.MediaIntentLedger, logger *slog.Logger) engine.MediaResolver {
	if logger == nil {
		logger = slog.Default()
	}
	return &mediaResolver{
		client:  client,
		decrypt: decrypt,
		store:   store,
		ledger:  ledger,
		logger:  logger,
		fetch:   newMediaHTTPClient(),
		reserve: mediaDeadlineReserve,
	}
}

// DingTalk's messageFiles/download API returns http:// object-storage URLs
// whose query string is a short-lived bearer signature. The same objects are
// served over https, so the adapter upgrades the scheme before it builds the
// request, accepts only https redirects, and never retries over plaintext.
// The URL is still untrusted egress input: resolve the host ourselves, reject
// every non-public answer, and dial the validated IP directly so DNS rebinding
// cannot redirect the connection into the local network. Proxy use is disabled
// because a proxy would resolve the target again and bypass this guarantee.
func newMediaHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = (&publicDownloadDialer{
		resolver: net.DefaultResolver,
		dialer:   &net.Dialer{Timeout: mediaFetchTimeout},
	}).DialContext
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxDownloadRedirects {
				return errors.New("too many redirects")
			}
			// net/http derives Referer from the previous URL. The query string
			// is a short-lived bearer credential, so it must never cross into a
			// redirect request, including an otherwise-allowed same-origin hop.
			req.Header.Del("Referer")
			return validateDownloadURL(req.URL)
		},
	}
}

type publicDownloadDialer struct {
	resolver *net.Resolver
	dialer   *net.Dialer
}

func (d *publicDownloadDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, errors.New("invalid download target address")
	}
	addrs, err := d.lookup(ctx, host)
	if err != nil || len(addrs) == 0 {
		return nil, errors.New("resolve download target failed")
	}
	for _, addr := range addrs {
		if !isPublicDownloadAddress(addr) {
			return nil, errors.New("blocked non-public download target")
		}
	}
	for _, addr := range addrs {
		conn, err := d.dialer.DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("connect to download target failed")
}

func (d *publicDownloadDialer) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr.Unmap()}, nil
	}
	addrs, err := d.resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for i := range addrs {
		addrs[i] = addrs[i].Unmap()
	}
	return addrs, nil
}

var nonPublicDownloadPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	// IPv6 transition mechanisms can encapsulate an otherwise-blocked IPv4
	// destination in an address that netip classifies as global unicast. The
	// download client does not need these legacy/local transition ranges, so
	// fail closed instead of attempting to decode every deployment-specific
	// mapping and risking a route into loopback or RFC1918 space.
	netip.MustParsePrefix("::/96"),          // deprecated IPv4-compatible
	netip.MustParsePrefix("64:ff9b:1::/48"), // local-use NAT64
	netip.MustParsePrefix("100::/64"),       // discard-only
	netip.MustParsePrefix("2001::/32"),      // Teredo
	netip.MustParsePrefix("2001:2::/48"),    // benchmarking
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2001:10::/28"), // deprecated ORCHID
	netip.MustParsePrefix("2001:20::/28"), // ORCHIDv2
	netip.MustParsePrefix("2002::/16"),    // 6to4
	netip.MustParsePrefix("3fff::/20"),    // documentation
}

var wellKnownNAT64Prefix = netip.MustParsePrefix("64:ff9b::/96")

func isPublicDownloadAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() {
		return false
	}
	if wellKnownNAT64Prefix.Contains(addr) {
		// The standard NAT64 prefix carries an IPv4 address in its low 32
		// bits. Permit a synthesized public target, but apply the complete IPv4
		// deny policy to prevent an attacker-controlled AAAA record from
		// smuggling loopback or RFC1918 through an apparently global IPv6 value.
		raw := addr.As16()
		return isPublicDownloadAddress(netip.AddrFrom4([4]byte(raw[12:16])))
	}
	for _, prefix := range nonPublicDownloadPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

// HasMedia is a pure decode of the already-received callback metadata. Remote
// work stays behind ResolveMedia, after dedup, identity and membership checks.
func (m *mediaResolver) HasMedia(msg channel.InboundMessage) bool {
	raw, err := decodeDingTalkRaw(msg)
	return err == nil && len(raw.Media) > 0
}

func (m *mediaResolver) ResolveMedia(ctx context.Context, inst engine.ResolvedInstallation, _ engine.ResolvedIdentity, _ pgtype.UUID, chatMessageID pgtype.UUID, msg channel.InboundMessage) channel.InboundMessage {
	raw, err := decodeDingTalkRaw(msg)
	if err != nil || len(raw.Media) == 0 {
		return msg
	}
	if m.client == nil || m.store == nil || m.ledger == nil {
		m.logWarn(msg, errors.New("media dependency missing"))
		return msg
	}
	row, ok := inst.Platform.(db.ChannelInstallation)
	if !ok {
		m.logWarn(msg, errors.New("installation platform row unavailable"))
		return msg
	}
	creds, err := decodeCredentials(row.Config, m.decrypt)
	if err != nil {
		m.logWarn(msg, fmt.Errorf("decode credentials: %w", err))
		return msg
	}

	fetchCtx := ctx
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		fetchCtx, cancel = context.WithDeadline(ctx, deadline.Add(-m.reserve))
		defer cancel()
	}

	refs := make([]channel.MediaRef, len(raw.Media))
	valid := make([]bool, len(raw.Media))
	failed := make([]*mediaFailure, len(raw.Media))
	ingest := func(i int) {
		ref, failure, err := m.ingest(ctx, fetchCtx, creds, inst, chatMessageID, raw.Media[i], i)
		if err != nil {
			m.logWarn(msg, err)
			failed[i] = failure
			return
		}
		refs[i], valid[i] = ref, true
	}

	var images, others []int
	for i, resource := range raw.Media {
		switch {
		case resource.kind() != channel.MsgTypeImage:
			others = append(others, i)
		case len(images) < maxImagesPerMessage:
			images = append(images, i)
		default:
			failed[i] = &mediaFailure{resource: resource, reason: mediaFailureOverImageLimit}
		}
	}
	var g errgroup.Group
	g.SetLimit(mediaFetchConcurrency)
	for _, i := range images {
		g.Go(func() error {
			ingest(i)
			return nil
		})
	}
	_ = g.Wait()
	for _, i := range others {
		ingest(i)
	}

	var failures []mediaFailure
	for i := range raw.Media {
		if valid[i] {
			msg.MediaRefs = append(msg.MediaRefs, refs[i])
		} else if failed[i] != nil {
			failures = append(failures, *failed[i])
		}
	}
	if len(failures) == 0 {
		return msg
	}
	notice := msg
	// An /issue turn's description is composed by locating the command line in
	// this body, so it is left exactly as it was stored.
	if _, isIssue := engine.ParseIssueCommand(msg.CommandText); !isIssue {
		msg.Text = annotateDingTalkMedia(msg.Text, failures)
	}
	// When the Router's own deadline has passed it drops the refs returned
	// here and sends NotifyMediaAbandoned for them; a second notice from this
	// side would tell the sender twice.
	if ctx.Err() == nil || len(msg.MediaRefs) == 0 {
		m.notify(inst, notice, mediaNoticeText(failures))
	}
	return msg
}

func dingtalkMediaObjectKey(inst engine.ResolvedInstallation, chatMessageID pgtype.UUID, resource dingtalkMediaResource, index int) string {
	sum := sha256.Sum256([]byte(util.UUIDToString(chatMessageID) + "\x00" + resource.Ref + "\x00" + fmt.Sprint(index)))
	return path.Join("workspaces", util.UUIDToString(inst.WorkspaceID), "dingtalk", util.UUIDToString(inst.ID), hex.EncodeToString(sum[:]))
}

type mediaFailureReason int

const (
	mediaFailureTooLarge mediaFailureReason = iota + 1
	mediaFailureOverImageLimit
	mediaFailureUnsupportedImage
	mediaFailureEmpty
	mediaFailureDownload
)

// mediaFailure is one resource that will not reach the agent, and why.
type mediaFailure struct {
	resource dingtalkMediaResource
	reason   mediaFailureReason
}

var (
	errMediaTooLarge         = errors.New("media exceeds the size limit")
	errMediaEmpty            = errors.New("media download is empty")
	errMediaUnsupportedImage = errors.New("media is not a supported image format")
	errMediaKeyNotOwned      = errors.New("media key owned by reconciler")
)

func mediaLimit(kind channel.MsgType) int64 {
	if kind == channel.MsgTypeImage {
		return maxInboundImageBytes
	}
	return maxInboundFileBytes
}

func (f mediaFailure) reasonText() string {
	switch f.reason {
	case mediaFailureTooLarge:
		return fmt.Sprintf("larger than the %d MB limit", mediaLimit(f.resource.kind())>>20)
	case mediaFailureOverImageLimit:
		return fmt.Sprintf("over the limit of %d images per message", maxImagesPerMessage)
	case mediaFailureUnsupportedImage:
		return "not a supported image format"
	case mediaFailureEmpty:
		return "the download was empty"
	default:
		return "DingTalk download failed"
	}
}

// text is the reason as written next to the marker in the body, led by the
// file name when there is one.
func (f mediaFailure) text() string {
	if name := dingTalkDisplayName(f.resource.Name); name != "" {
		return name + ", " + f.reasonText()
	}
	return f.reasonText()
}

func (f mediaFailure) label() string {
	switch f.resource.kind() {
	case channel.MsgTypeFile:
		if name := dingTalkDisplayName(f.resource.Name); name != "" {
			return name
		}
		return "File"
	case channel.MsgTypeAudio:
		return "Voice message"
	case channel.MsgTypeVideo:
		return "Video"
	default:
		return "Image"
	}
}

// annotateDingTalkMedia tells the agent which markers have nothing behind
// them. Each failed resource's marker gets a suffix on its own line, so
// blockquote prefixes stay intact. The suffix never contains a marker, so
// every marker occurrence, and with it the InlineIndex of the resources that
// were attached, stays where it was.
func annotateDingTalkMedia(text string, failures []mediaFailure) string {
	type insertion struct {
		offset int
		suffix string
	}
	insertions := make([]insertion, 0, len(failures))
	for _, failure := range failures {
		marker := failure.resource.placeholder()
		offset := nthMarkerIndex(text, marker, failure.resource.InlineIndex)
		if offset < 0 {
			continue
		}
		insertions = append(insertions, insertion{
			offset: offset + len(marker),
			suffix: " (not attached: " + failure.text() + ")",
		})
	}
	sort.SliceStable(insertions, func(i, j int) bool { return insertions[i].offset > insertions[j].offset })
	for _, ins := range insertions {
		text = text[:ins.offset] + ins.suffix + text[ins.offset:]
	}
	return text
}

// nthMarkerIndex returns the byte offset of occurrence n (from 0) of marker.
func nthMarkerIndex(text, marker string, n int) int {
	offset := 0
	for i := 0; ; i++ {
		found := strings.Index(text[offset:], marker)
		if found < 0 || n < 0 {
			return -1
		}
		if i == n {
			return offset + found
		}
		offset += found + len(marker)
	}
}

func mediaNoticeText(failures []mediaFailure) string {
	var b strings.Builder
	b.WriteString("⚠️ Not passed to the agent:")
	for _, failure := range failures {
		b.WriteString("\n- " + failure.label() + ": " + failure.reasonText())
	}
	return b.String()
}

const mediaAbandonedNotice = "⚠️ The attachments in your message could not be fetched in time, so the agent will not see them. Please send them again."

// ingest carries one resource from download code to MediaRef. The ledger row
// goes first: from then on every failure leaves an intent the reconciler
// settles, and nothing here deletes anything. ctx bounds the ledger write and
// the upload; fetchCtx, which ends earlier, bounds the download.
//
// A non-nil error means the resource was not attached. The failure is nil
// when there is nothing to tell the sender: a key the reconciler already owns
// is a duplicate delivery of a message that was handled.
func (m *mediaResolver) ingest(ctx, fetchCtx context.Context, creds credentials, inst engine.ResolvedInstallation, chatMessageID pgtype.UUID, res dingtalkMediaResource, index int) (channel.MediaRef, *mediaFailure, error) {
	fail := func(reason mediaFailureReason, err error) (channel.MediaRef, *mediaFailure, error) {
		return channel.MediaRef{}, &mediaFailure{resource: res, reason: reason}, err
	}
	key := dingtalkMediaObjectKey(inst, chatMessageID, res, index)
	link := m.store.ObjectURL(key)
	owned, err := m.ledger.RecordPendingMediaObject(ctx, engine.RecordPendingMediaObjectParams{
		StorageKey:     key,
		WorkspaceID:    inst.WorkspaceID,
		ChatMessageID:  chatMessageID,
		StorageURL:     link,
		InstallationID: inst.ID,
	})
	if err != nil {
		return fail(mediaFailureDownload, fmt.Errorf("record media intent: %w", err))
	}
	if !owned {
		return channel.MediaRef{}, nil, errMediaKeyNotOwned
	}
	data, responseType, err := m.fetchByCode(fetchCtx, creds, res.Ref, mediaLimit(res.kind()))
	switch {
	case errors.Is(err, errMediaTooLarge):
		return fail(mediaFailureTooLarge, err)
	case errors.Is(err, errMediaEmpty):
		return fail(mediaFailureEmpty, err)
	case err != nil:
		return fail(mediaFailureDownload, err)
	}
	contentType, ok := dingtalkMediaContentType(res, data, responseType)
	if !ok {
		return fail(mediaFailureUnsupportedImage, fmt.Errorf("%w: %q", errMediaUnsupportedImage, contentType))
	}
	filename := dingtalkMediaFilename(res, index, contentType)
	if _, err := m.store.Upload(ctx, key, data, contentType, filename); err != nil {
		return fail(mediaFailureDownload, fmt.Errorf("upload media: %w", err))
	}
	return channel.MediaRef{
		Type:              res.kind(),
		StorageKey:        key,
		StorageURL:        link,
		Filename:          filename,
		MimeType:          contentType,
		SizeBytes:         int64(len(data)),
		InlinePlaceholder: res.placeholder(),
		InlineIndex:       res.InlineIndex,
	}, nil, nil
}

// fetchByCode returns the object's bytes and the response Content-Type. Only
// a callback's downloadCode is ever sent: the API rejects pictureDownloadCode.
func (m *mediaResolver) fetchByCode(ctx context.Context, creds credentials, code string, limit int64) ([]byte, string, error) {
	downloadURL, err := m.client.messageFileDownloadURL(ctx, creds.AppKey, creds.AppSecret, creds.RobotCode, code)
	if err != nil {
		return nil, "", fmt.Errorf("resolve download url: %w", err)
	}
	return m.fetchBytes(ctx, downloadURL, limit)
}

func (m *mediaResolver) fetchBytes(ctx context.Context, rawURL string, limit int64) ([]byte, string, error) {
	target, err := httpsDownloadURL(rawURL)
	if err != nil {
		return nil, "", err
	}
	fetchCtx, cancel := context.WithTimeout(ctx, mediaFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, target, nil)
	if err != nil {
		return nil, "", errors.New("build media download request failed")
	}
	resp, err := m.fetch.Do(req)
	if err != nil {
		// net/http's *url.Error includes the full request URL. DingTalk download
		// URLs are short-lived bearer credentials, so unwrap it before the caller
		// logs the error and never persist the signed query string.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			return nil, "", fmt.Errorf("download media request failed: %w", urlErr.Err)
		}
		return nil, "", errors.New("download media request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	// No Range header is sent, so anything but 200 is not the whole object;
	// a 206 in particular would be stored as a truncated file.
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("download media: http %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, "", errMediaTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", fmt.Errorf("read media: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, "", errMediaTooLarge
	}
	if len(data) == 0 {
		// A download this resolver cut short can arrive as a 200 with an empty body
		// instead of a transport error: the host returns as the request is abandoned,
		// and its headers land before the client notices the deadline. That is the
		// download failing, not an empty object — "the download was empty" would tell
		// the sender their file was empty when this resolver stopped reading it.
		if ctxErr := fetchCtx.Err(); ctxErr != nil {
			return nil, "", fmt.Errorf("download media: %w", ctxErr)
		}
		return nil, "", errMediaEmpty
	}
	return data, stripContentTypeParams(resp.Header.Get("Content-Type")), nil
}

// httpsDownloadURL returns the URL to request for a provider-issued download
// URL. An http URL is upgraded by replacing only its scheme, so the host,
// port, path and signed query are sent byte for byte; any other scheme is
// refused. Errors never contain the URL.
func httpsDownloadURL(rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", errors.New("invalid media download URL")
	}
	if parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return "", errors.New("invalid media download URL shape")
	}
	switch {
	case strings.EqualFold(parsed.Scheme, "https"):
		return rawURL, nil
	case strings.EqualFold(parsed.Scheme, "http") && len(rawURL) > len(parsed.Scheme) && strings.EqualFold(rawURL[:len(parsed.Scheme)], parsed.Scheme):
		return "https" + rawURL[len(parsed.Scheme):], nil
	default:
		return "", fmt.Errorf("invalid media download URL scheme %q", parsed.Scheme)
	}
}

// validateDownloadURL checks a URL that is about to be requested: an upgraded
// download URL or a redirect target. Only https is allowed.
func validateDownloadURL(parsed *url.URL) error {
	if parsed == nil || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return errors.New("invalid media download URL shape")
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return errors.New("disallowed non-HTTPS media download URL")
	}
	return nil
}

// notify tells the sender, in the conversation the message came from, what
// was not passed to the agent. It runs on its own goroutine and deadline so
// the Router's bind does not wait on a chat write; DrainMediaNotices waits
// for it.
func (m *mediaResolver) notify(inst engine.ResolvedInstallation, msg channel.InboundMessage, text string) {
	m.notices.Add(1)
	go func() {
		defer m.notices.Done()
		ctx, cancel := context.WithTimeout(context.Background(), mediaNoticeTimeout)
		defer cancel()
		m.sendNotice(ctx, inst, msg, text)
	}()
}

func (m *mediaResolver) sendNotice(ctx context.Context, inst engine.ResolvedInstallation, msg channel.InboundMessage, text string) {
	if m.client == nil {
		return
	}
	if _, err := sendInstallationText(ctx, m.client, m.decrypt, inst, targetFromMessage(msg), text); err != nil {
		m.logger.Warn("dingtalk media notice not delivered", "message_id", msg.MessageID, "error", err)
	}
}

// DrainMediaNotices returns once every notice started by ResolveMedia has
// finished. Each runs under mediaNoticeTimeout, which bounds the wait.
func (m *mediaResolver) DrainMediaNotices() {
	m.notices.Wait()
}

// NotifyMediaAbandoned covers the one loss ResolveMedia cannot see: the
// Router's own media deadline passed, so this resolver never ran, or the refs
// it returned were dropped. Failures ResolveMedia saw were already reported.
func (m *mediaResolver) NotifyMediaAbandoned(ctx context.Context, inst engine.ResolvedInstallation, msg channel.InboundMessage, a engine.MediaAbandonment) {
	if a.Started && len(a.Dropped) == 0 {
		return
	}
	if !m.HasMedia(msg) {
		return
	}
	m.sendNotice(ctx, inst, msg, mediaAbandonedNotice)
}

func (m *mediaResolver) logWarn(msg channel.InboundMessage, err error) {
	m.logger.Warn("dingtalk media resolve skipped", "message_id", msg.MessageID, "error", err)
}
