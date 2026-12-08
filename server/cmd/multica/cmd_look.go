package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/multica-ai/multica/server/internal/cli"
)

var lookCmd = &cobra.Command{
	Use:   "look",
	Short: "Capture a simulator screen and crop the region you are reviewing",
	Long: `Capture a simulator screen, crop one region of it, and optionally put a
reference image next to the crop.

This is the verification step for a UI change. Reviewing a full screenshot costs
several round trips — take it, guess a crop offset, look, guess again — and a
full-resolution phone screen downscaled to a model's image budget hides the very
detail under review (a button's edge, a divider inset, a corner radius). One
call here returns exactly the region you asked about at a size that survives the
image pipeline.

Give the region as fractions of the screen (--rect) when the target image may be
a different size from the live screen: 0.72,0.03,0.12,0.08 addresses the same
place on a 556pt reference screen and a 1290px capture. --region takes pixels of
the capture when you measured them directly.

With --ref, the reference is cropped to the same fractions and placed on the
LEFT of a side-by-side image; the live capture is on the right. That is the
comparison the review needs: what it should look like, next to what it does.

The command also drives the screen it captures — --appearance, --launch and
--url are applied before the screenshot, so "make it dark, open the sheet, then
show me the header" is one call instead of four.`,
	Example: `  # The close button in a sheet header, at review size
  $ multica look --rect 0.72,0.03,0.12,0.08

  # Dark mode, open the picker first, then compare against the reference
  $ multica look --appearance dark --url "multica://multica-s/chat-agent-picker" \
      --settle 6s --rect 0.7,0.02,0.2,0.1 --ref ~/Desktop/cindy-sheet.png

  # A region measured in pixels of a 1290-wide capture
  $ multica look --region 900,80,300,240 --json`,
	Args: exactArgs(0),
	RunE: runLook,
}

func init() {
	lookCmd.Flags().String("simulator", "", "Simulator UDID (default: the only booted simulator)")
	lookCmd.Flags().String("appearance", "", "Set the simulator appearance before capture: light or dark")
	lookCmd.Flags().String("launch", "", "Bundle id to launch before capture")
	lookCmd.Flags().String("url", "", "Deep link to open before capture")
	lookCmd.Flags().Duration("settle", 2*time.Second, "Wait after --appearance/--launch/--url before the screenshot")
	lookCmd.Flags().String("rect", "", "Crop region as fractions of the screen: x,y,w,h (each 0..1)")
	lookCmd.Flags().String("region", "", "Crop region in pixels of the capture: x,y,w,h")
	lookCmd.Flags().String("ref", "", "Reference image to crop identically and place on the left")
	lookCmd.Flags().Int("width", 0, "Maximum width of each output half in pixels (default: 1100 single, 620 per half when comparing)")
	lookCmd.Flags().String("out", "", "Output PNG path (default: <temp>/look-<unix>.png)")
	lookCmd.Flags().Bool("json", false, "Print capture metadata as JSON")
}

func runLook(cmd *cobra.Command, _ []string) error {
	flags := cmd.Flags()
	rectFlag, _ := flags.GetString("rect")
	regionFlag, _ := flags.GetString("region")
	if strings.TrimSpace(rectFlag) != "" && strings.TrimSpace(regionFlag) != "" {
		return fmt.Errorf("--rect and --region are alternatives: --rect is fractions of the screen, --region is pixels of the capture")
	}
	var fractions lookRect
	haveFractions := strings.TrimSpace(rectFlag) != ""
	if haveFractions {
		parsed, err := parseLookRect(rectFlag)
		if err != nil {
			return err
		}
		fractions = parsed
	}
	var region lookRect
	if strings.TrimSpace(regionFlag) != "" {
		parsed, err := parseLookRect(regionFlag)
		if err != nil {
			return err
		}
		// Pixels are only meaningful as a rectangle, so the same parser is
		// reused and the "fraction" reading is refused explicitly below.
		region = parsed
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	udid, err := resolveLookSimulator(ctx, mustFlagString(flags, "simulator"))
	if err != nil {
		return err
	}

	appearance := strings.ToLower(strings.TrimSpace(mustFlagString(flags, "appearance")))
	if appearance != "" {
		if appearance != "light" && appearance != "dark" {
			return fmt.Errorf("--appearance accepts light or dark, got %q", appearance)
		}
		if err := runSimctl(ctx, "ui", udid, "appearance", appearance); err != nil {
			return err
		}
	}
	if bundle := strings.TrimSpace(mustFlagString(flags, "launch")); bundle != "" {
		if err := runSimctl(ctx, "launch", udid, bundle); err != nil {
			return err
		}
	}
	if link := strings.TrimSpace(mustFlagString(flags, "url")); link != "" {
		// openurl can raise the system "Open in <app>?" confirmation, which
		// nothing here can dismiss; the screenshot then shows that alert. Say
		// so in the error path rather than pretending the link was followed.
		if err := runSimctl(ctx, "openurl", udid, link); err != nil {
			return fmt.Errorf("%w (a deep link that raises the system confirmation alert cannot be followed without a tap)", err)
		}
	}
	if settle, _ := flags.GetDuration("settle"); settle > 0 {
		select {
		case <-time.After(settle):
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	rawPath := filepath.Join(os.TempDir(), fmt.Sprintf("look-raw-%d.png", time.Now().UnixNano()))
	defer os.Remove(rawPath)
	if err := runSimctl(ctx, "io", udid, "screenshot", rawPath); err != nil {
		return err
	}
	shot, err := decodeImage(rawPath)
	if err != nil {
		return fmt.Errorf("decode screenshot: %w", err)
	}
	sourceRect := shot.Bounds()
	sourceW, sourceH := sourceRect.Dx(), sourceRect.Dy()

	crop, err := lookCropRect(fractions, haveFractions, region, sourceW, sourceH)
	if err != nil {
		return err
	}

	refPath := strings.TrimSpace(mustFlagString(flags, "ref"))
	width, _ := flags.GetInt("width")
	if width <= 0 {
		width = 1100
		if refPath != "" {
			width = 620
		}
	}

	live := scaleToWidth(cropRGBA(shot, crop), width)

	out := live
	refFractions := fractionsOf(crop, sourceW, sourceH)
	if refPath != "" {
		ref, err := decodeImage(refPath)
		if err != nil {
			return fmt.Errorf("decode --ref: %w", err)
		}
		refRect := rectFromFractions(refFractions, ref.Bounds().Dx(), ref.Bounds().Dy())
		refCrop := scaleToWidth(cropRGBA(ref, refRect), width)
		out = sideBySide(refCrop, live)
	}

	outPath := strings.TrimSpace(mustFlagString(flags, "out"))
	if outPath == "" {
		outPath = filepath.Join(os.TempDir(), fmt.Sprintf("look-%d.png", time.Now().Unix()))
	}
	if err := writePNG(outPath, out); err != nil {
		return err
	}

	if asJSON, _ := flags.GetBool("json"); asJSON {
		payload := map[string]any{
			"path":       outPath,
			"width":      out.Bounds().Dx(),
			"height":     out.Bounds().Dy(),
			"simulator":  udid,
			"source":     map[string]int{"width": sourceW, "height": sourceH},
			"region":     []int{crop.x, crop.y, crop.w, crop.h},
			"appearance": appearance,
			"reference":  refPath != "",
		}
		return cli.PrintJSON(os.Stdout, payload)
	}
	if refPath != "" {
		fmt.Printf("%s  %dx%d  ref(left) %s · live(right) region %d,%d %dx%d of %dx%d\n",
			outPath, out.Bounds().Dx(), out.Bounds().Dy(), shrinkPath(refPath),
			crop.x, crop.y, crop.w, crop.h, sourceW, sourceH)
		return nil
	}
	fmt.Printf("%s  %dx%d  region %d,%d %dx%d of %dx%d\n",
		outPath, out.Bounds().Dx(), out.Bounds().Dy(),
		crop.x, crop.y, crop.w, crop.h, sourceW, sourceH)
	return nil
}

// lookRect is a rectangle in whatever unit the flag carried: fractions of the
// screen for --rect, pixels for --region. One type keeps the parsing, the
// validation and the error wording in a single place.
type lookRect struct {
	x, y, w, h float64
}

func parseLookRect(raw string) (lookRect, error) {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	if len(parts) != 4 {
		return lookRect{}, fmt.Errorf("want x,y,w,h — four comma-separated numbers, got %q", raw)
	}
	var values [4]float64
	for i, part := range parts {
		value, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil {
			return lookRect{}, fmt.Errorf("region component %q is not a number: %w", part, err)
		}
		values[i] = value
	}
	rect := lookRect{x: values[0], y: values[1], w: values[2], h: values[3]}
	if rect.w <= 0 || rect.h <= 0 {
		return lookRect{}, fmt.Errorf("region %q has no area: width and height must be positive", raw)
	}
	return rect, nil
}

// lookCropRect resolves the flag into pixels of the capture. Fractions are
// clamped so a region that runs slightly off-screen (a header touching the top
// edge) still returns the part that exists.
func lookCropRect(fractions lookRect, haveFractions bool, region lookRect, sourceW, sourceH int) (pixelRect, error) {
	if sourceW <= 0 || sourceH <= 0 {
		return pixelRect{}, fmt.Errorf("capture is empty")
	}
	if haveFractions {
		if fractions.x < 0 || fractions.y < 0 || fractions.x >= 1 || fractions.y >= 1 {
			return pixelRect{}, fmt.Errorf("--rect starts outside the screen: x and y are fractions in 0..1")
		}
		return rectFromFractions(fractions, sourceW, sourceH), nil
	}
	if region.w > 0 || region.h > 0 {
		r := pixelRect{
			x: int(region.x), y: int(region.y),
			w: int(region.w), h: int(region.h),
		}
		return clampCropRect(r, sourceW, sourceH)
	}
	return pixelRect{x: 0, y: 0, w: sourceW, h: sourceH}, nil
}

func resolveLookSimulator(ctx context.Context, requested string) (string, error) {
	if requested = strings.TrimSpace(requested); requested != "" {
		return requested, nil
	}
	output, err := exec.CommandContext(ctx, "xcrun", "simctl", "list", "devices", "booted", "--json").Output()
	if err != nil {
		return "", fmt.Errorf("list booted simulators: %w (look needs macOS with Xcode command line tools)", err)
	}
	var listed struct {
		Devices map[string][]struct {
			UDID  string `json:"udid"`
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(output, &listed); err != nil {
		return "", fmt.Errorf("parse booted simulator list: %w", err)
	}
	type booted struct{ udid, name string }
	var devices []booted
	for _, entries := range listed.Devices {
		for _, entry := range entries {
			if strings.EqualFold(entry.State, "Booted") {
				devices = append(devices, booted{udid: entry.UDID, name: entry.Name})
			}
		}
	}
	switch len(devices) {
	case 0:
		return "", fmt.Errorf("no booted simulator: boot one (xcrun simctl boot <udid>) or pass --simulator")
	case 1:
		return devices[0].udid, nil
	default:
		// Guessing "booted" here is what makes a capture land on the wrong
		// device, which is indistinguishable from a UI bug in the image.
		sort.Slice(devices, func(i, j int) bool { return devices[i].name < devices[j].name })
		names := make([]string, 0, len(devices))
		for _, device := range devices {
			names = append(names, fmt.Sprintf("%s (%s)", device.name, device.udid))
		}
		return "", fmt.Errorf("%d simulators are booted: %s — pass --simulator <udid>", len(devices), strings.Join(names, ", "))
	}
}

func runSimctl(ctx context.Context, args ...string) error {
	output, err := exec.CommandContext(ctx, "xcrun", append([]string{"simctl"}, args...)...).CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message == "" {
			return fmt.Errorf("xcrun simctl %s: %w", strings.Join(args, " "), err)
		}
		return fmt.Errorf("xcrun simctl %s: %w: %s", strings.Join(args, " "), err, message)
	}
	return nil
}

func mustFlagString(flags *pflag.FlagSet, name string) string {
	value, _ := flags.GetString(name)
	return value
}

func shrinkPath(path string) string {
	home, err := os.UserHomeDir()
	if err == nil && strings.HasPrefix(path, home+string(os.PathSeparator)) {
		return "~" + strings.TrimPrefix(path, home)
	}
	return path
}
