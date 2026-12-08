package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nourddinak/crashdash/internal/crashdash"
	"golang.org/x/term"
)

// ---- prompts ------------------------------------------------------------------

var stdin = bufio.NewReader(os.Stdin)

func ask(q string) (string, error) {
	fmt.Print(q)
	line, err := stdin.ReadString('\n')
	if err != nil && (line == "" || !errors.Is(err, io.EOF)) {
		return "", errors.New("unexpected end of input")
	}
	return strings.TrimSpace(line), nil
}

// askHidden reads a line without echoing it (falls back to plain reading when stdin isn't a terminal).
func askHidden(q string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return ask(q)
	}
	fmt.Print(q)
	b, err := term.ReadPassword(fd)
	fmt.Println()
	return string(b), err
}

func newPassword() (string, error) {
	for {
		pw, err := askHidden(fmt.Sprintf("Password (min %d characters): ", crashdash.MinPasswordLength))
		if err != nil {
			return "", err
		}
		if len(pw) < crashdash.MinPasswordLength {
			fmt.Println("Too short.")
			continue
		}
		again, err := askHidden("Repeat password: ")
		if err != nil {
			return "", err
		}
		if again != pw {
			fmt.Println("Passwords do not match.")
			continue
		}
		return pw, nil
	}
}

// ---- create-admin -------------------------------------------------------------

var usernameRe = regexp.MustCompile(`^[\w.@-]{3,100}$`)

// createAdmin manages the single owner account. There is no sign-up page; this is the only way in.
func createAdmin(args []string) error {
	cfg, err := crashdash.LoadConfig()
	if err != nil {
		return err
	}
	db, err := crashdash.OpenDB(cfg.DBPath)
	if err != nil {
		return err
	}
	defer db.Close()
	owner, err := crashdash.GetOwner(db)
	if err != nil {
		return err
	}
	flag := ""
	if len(args) > 0 {
		flag = args[0]
	}
	if flag == "" {
		if owner != nil {
			return fmt.Errorf("an owner account already exists (%q). Use --reset-password, --reset-2fa or --unlock", owner.Username)
		}
		username := ""
		for !usernameRe.MatchString(username) {
			if username, err = ask("Username (3-100 chars, letters/digits/._@-): "); err != nil {
				return err
			}
		}
		pw, err := newPassword()
		if err != nil {
			return err
		}
		if _, err := db.Exec("INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, ?)", username, crashdash.HashPassword(pw), time.Now().UnixMilli()); err != nil {
			return err
		}
		crashdash.Audit(db, "admin.created", "cli", map[string]any{"username": username})
		fmt.Printf("\nOwner %q created. Open %s/login — you will be asked to set up 2FA on first login.\n", username, cfg.PublicURL)
		return nil
	}
	if owner == nil {
		return errors.New("no owner account yet. Run create-admin without options first")
	}
	switch flag {
	case "--reset-password":
		pw, err := newPassword()
		if err != nil {
			return err
		}
		db.Exec("UPDATE users SET password_hash = ? WHERE id = ?", crashdash.HashPassword(pw), owner.ID)
		crashdash.DeleteAllSessions(db, owner.ID)
		crashdash.ClearFailures(db, owner.ID)
		crashdash.Audit(db, "password.reset_cli", "cli", nil)
		fmt.Println("Password changed; all sessions logged out.")
	case "--reset-2fa":
		if err := crashdash.ResetTOTP(db, owner.ID); err != nil {
			return err
		}
		crashdash.Audit(db, "2fa.reset_cli", "cli", nil)
		fmt.Println("2FA removed; all sessions logged out. You will set up 2FA again at next login.")
	case "--unlock":
		crashdash.ClearFailures(db, owner.ID)
		crashdash.Audit(db, "login.unlocked_cli", "cli", nil)
		fmt.Println("Account unlocked.")
	default:
		return fmt.Errorf("unknown option %s", flag)
	}
	return nil
}

// ---- send-test ------------------------------------------------------------------

func flagValue(args []string, name, def string) string {
	for i, a := range args {
		if a == "--"+name {
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
				return args[i+1]
			}
			return "true"
		}
		if strings.HasPrefix(a, "--"+name+"=") {
			return strings.TrimPrefix(a, "--"+name+"=")
		}
	}
	return def
}

func randInt(n int) int {
	x, _ := rand.Int(rand.Reader, big.NewInt(int64(n)))
	return int(x.Int64())
}

func uuid() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func testTraces(pkg string) []string {
	return []string{
		fmt.Sprintf("java.lang.NullPointerException: Attempt to invoke virtual method 'int java.lang.String.length()' on a null object reference\n"+
			"\tat %s.ui.MainActivity.renderTitle(MainActivity.kt:%d)\n\tat %s.ui.MainActivity.onCreate(MainActivity.kt:21)\n"+
			"\tat android.app.Activity.performCreate(Activity.java:8595)\n\tat android.app.ActivityThread.main(ActivityThread.java:8177)", pkg, 40+randInt(5), pkg),
		fmt.Sprintf("java.lang.RuntimeException: Unable to start service %s.sync.SyncService@1a2b3c\n"+
			"\tat android.app.ActivityThread.handleServiceArgs(ActivityThread.java:4839)\n\tat android.os.Handler.dispatchMessage(Handler.java:106)\n"+
			"Caused by: java.lang.IllegalStateException: Database not open\n\tat %s.data.Repository.query(Repository.kt:88)\n"+
			"\tat %s.sync.SyncService.onStartCommand(SyncService.kt:30)\n\t... 2 more", pkg, pkg, pkg),
		fmt.Sprintf("java.lang.IndexOutOfBoundsException: Index 3 out of bounds for length 3\n\tat java.util.ArrayList.get(ArrayList.java:437)\n"+
			"\tat %s.ui.list.ItemAdapter.onBindViewHolder(ItemAdapter.kt:55)\n"+
			"\tat androidx.recyclerview.widget.RecyclerView$Adapter.bindViewHolder(RecyclerView.java:7254)", pkg),
		fmt.Sprintf("java.lang.OutOfMemoryError: Failed to allocate a 268435472 byte allocation\n\tat android.graphics.Bitmap.nativeCreate(Native Method)\n"+
			"\tat %s.image.Thumbnailer.decode(Thumbnailer.kt:12)", pkg),
	}
}

var testDevices = [][4]string{
	{"samsung", "SM-S918B", "14", "140000"},
	{"samsung", "SM-A546B", "13", "130100"},
	{"Google", "Pixel 8", "15", ""},
	{"Xiaomi", "2201117TG", "12", ""},
}

// sendTest sends fake ACRA reports, so you can test without a phone.
func sendTest(args []string) error {
	base := flagValue(args, "url", os.Getenv("PUBLIC_URL"))
	if base == "" {
		base = "http://localhost:3000"
	}
	url := strings.TrimRight(base, "/") + "/api/ingest/acra"
	appID, key := flagValue(args, "app", ""), flagValue(args, "key", "")
	if appID == "" || key == "" {
		return errors.New("usage: crashdash send-test --app <appId> --key <ingestKey> [--url ...] [--package ...] [--gzip] [--count N] [--variant 0..3]")
	}
	pkg := flagValue(args, "package", "com.example.app")
	n, _ := strconv.Atoi(flagValue(args, "count", "1"))
	ver, _ := strconv.Atoi(flagValue(args, "version", "42"))
	client := &http.Client{Timeout: 20 * time.Second}
	for i := 0; i < max(1, n); i++ {
		variant := randInt(4)
		if v := flagValue(args, "variant", ""); v != "" {
			variant, _ = strconv.Atoi(v)
		}
		d := testDevices[randInt(len(testDevices))]
		custom := map[string]string{"security_patch": "2026-11-01", "install_type": "update", "foreground": "true"}
		if randInt(10) < 3 {
			custom["install_type"] = "fresh"
		}
		if randInt(10) < 2 {
			custom["foreground"] = "false"
		}
		if d[3] != "" {
			sem, _ := strconv.Atoi(d[3])
			custom["one_ui"] = fmt.Sprintf("%d.%d", (sem-90000)/10000, (sem%10000)/100)
		}
		report := map[string]any{
			"REPORT_ID": uuid(), "APP_VERSION_CODE": ver, "APP_VERSION_NAME": fmt.Sprintf("1.%d.0", ver), "PACKAGE_NAME": pkg,
			"ANDROID_VERSION": d[2], "BRAND": d[0], "PHONE_MODEL": d[1], "PRODUCT": d[1],
			"STACK_TRACE":         testTraces(pkg)[((variant%4)+4)%4],
			"THREAD_DETAILS":      map[string]any{"id": 2, "name": "main", "priority": 5, "groupName": "main"},
			"USER_APP_START_DATE": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano),
			"USER_CRASH_DATE":     time.Now().UTC().Format(time.RFC3339Nano),
			"CUSTOM_DATA":         custom, "INSTALLATION_ID": uuid(), "IS_SILENT": false,
		}
		body, _ := json.Marshal(report)
		req, _ := http.NewRequest("POST", url, nil)
		req.Header.Set("Content-Type", "application/json")
		req.SetBasicAuth(appID, key)
		if flagValue(args, "gzip", "") != "" {
			var buf bytes.Buffer
			zw := gzip.NewWriter(&buf)
			zw.Write(body)
			zw.Close()
			body = buf.Bytes()
			req.Header.Set("Content-Encoding", "gzip")
		}
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		res, err := client.Do(req)
		if err != nil {
			return err
		}
		out, _ := io.ReadAll(res.Body)
		res.Body.Close()
		fmt.Printf("#%d variant %d: HTTP %d %s\n", i+1, variant%4, res.StatusCode, strings.TrimSpace(string(out)))
	}
	return nil
}
