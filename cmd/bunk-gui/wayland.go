package main

// libwayland-client reports errors through wl_log, and wl_abort writes its
// reason there just before it aborts the process. GTK passes those
// messages to GLib at debug level, and gotk4 drops a domain's debug
// messages unless G_MESSAGES_DEBUG names it, so a crash in the Wayland
// client left no reason in the journal. bunk-gui writes them to stderr
// itself, and runApp sets the traceback level to crash, so such an abort
// also leaves a core dump with the C stack (coredumpctl).

/*
#cgo LDFLAGS: -ldl
#include <dlfcn.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

typedef void (*bunk_wl_log_func)(const char *, va_list);

// bunk_wl_log writes one libwayland-client message to stderr in a single
// write, so it stays whole: it may be the last thing the process says.
static void bunk_wl_log(const char *fmt, va_list ap) {
	char buf[1024];
	int n = snprintf(buf, sizeof buf, "bunk-gui: wayland: ");
	vsnprintf(buf + n, sizeof buf - n - 1, fmt, ap);
	size_t len = strlen(buf);
	if (buf[len - 1] != '\n') {
		buf[len++] = '\n';
	}
	ssize_t w = write(STDERR_FILENO, buf, len);
	(void)w;
}

// bunk_wl_log_install replaces the handler of libwayland-client's messages
// when the library is loaded; found at run time, so bunk-gui needs no
// Wayland headers to build.
static int bunk_wl_log_install(void) {
	void (*set)(bunk_wl_log_func) = (void (*)(bunk_wl_log_func))dlsym(RTLD_DEFAULT, "wl_log_set_handler_client");
	if (!set) {
		return 0;
	}
	set(bunk_wl_log);
	return 1;
}

// bunk_wl_connect_fails asks libwayland-client to connect, for the test
// of bunk_wl_log: without XDG_RUNTIME_DIR it logs why it cannot. It
// reports whether the library was found.
static int bunk_wl_connect_fails(void) {
	void *(*connect)(const char *) = (void *(*)(const char *))dlsym(RTLD_DEFAULT, "wl_display_connect");
	if (!connect) {
		return 0;
	}
	void *d = connect("bunk-no-such-display");
	return d == NULL;
}
*/
import "C"

// logWayland writes libwayland-client's messages to stderr from now on, in
// place of GTK's handler, which logs them at debug level. It reports
// whether libwayland-client is loaded. GDK installs its handler when it
// opens the display, so call this after that.
func logWayland() bool { return C.bunk_wl_log_install() != 0 }

// waylandConnectFails makes libwayland-client log a message, for
// TestLogWayland: it connects to a display that cannot exist. It reports
// whether the library was found and the connection failed.
func waylandConnectFails() bool { return C.bunk_wl_connect_fails() != 0 }
