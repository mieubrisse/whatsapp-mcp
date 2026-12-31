// C side of package ax. See ax_darwin.h for the ownership rule.
//
// Memory: every CF object obtained from a Copy or Create call is released on
// every path before the function returns. Elements read out of a children
// array are borrowed from that array; one that outlives it is CFRetain'ed
// first.
//
// Liveness: nothing here uses AppKit's NSWorkspace or NSRunningApplication.
// Their state is refreshed by notifications on the main run loop, which a Go
// process never runs, so it goes stale (measured: frontmostApplication stuck
// on one app for minutes). Processes are read from the kernel (proc_*) on
// every call. The active app is read in Go (front.go) through lsappinfo.

#include <ApplicationServices/ApplicationServices.h>
#include <CoreAudio/CoreAudio.h>
#include <dispatch/dispatch.h>
#include <libproc.h>
#include <stdlib.h>
#include <string.h>

#include "ax_darwin.h"

// Pruning limits for the depth-first search. The design spike measured
// 65-120 ms per lookup with these values.
static const int kMaxDepth = 40;
static const int kMaxNodes = 6000;

// An error that ends a lookup: the app stopped answering within the messaging
// timeout, or it has gone away. Anything else (no value, unsupported
// attribute) only means this element lacks the attribute.
static bool is_fatal(AXError err) {
	return err == kAXErrorCannotComplete || err == kAXErrorInvalidUIElement;
}

// Owned UTF-8 copy of a CFString, or NULL if it cannot be converted.
static char *copy_utf8(CFStringRef s) {
	CFIndex len = CFStringGetLength(s);
	CFIndex size = CFStringGetMaximumSizeForEncoding(len, kCFStringEncodingUTF8) + 1;
	char *buf = malloc((size_t)size);
	if (buf == NULL) {
		return NULL;
	}
	if (!CFStringGetCString(s, buf, size, kCFStringEncodingUTF8)) {
		free(buf);
		return NULL;
	}
	return buf;
}

// Copies a string-valued attribute into *out (owned), or sets *out to NULL if
// the attribute is missing or not a string. Returns a fatal AXError, or
// kAXErrorSuccess.
static AXError copy_string_attr(AXUIElementRef el, CFStringRef attr, CFStringRef *out) {
	*out = NULL;
	CFTypeRef v = NULL;
	AXError err = AXUIElementCopyAttributeValue(el, attr, &v);
	if (err != kAXErrorSuccess || v == NULL) {
		return is_fatal(err) ? err : kAXErrorSuccess;
	}
	if (CFGetTypeID(v) != CFStringGetTypeID()) {
		CFRelease(v);
		return kAXErrorSuccess;
	}
	*out = (CFStringRef)v;
	return kAXErrorSuccess;
}

// Sets *eq to whether the attribute equals want. Returns a fatal AXError, or
// kAXErrorSuccess.
static AXError attr_equals(AXUIElementRef el, CFStringRef attr, CFStringRef want, bool *eq) {
	CFStringRef v = NULL;
	AXError err = copy_string_attr(el, attr, &v);
	*eq = v != NULL && CFEqual(v, want);
	if (v != NULL) {
		CFRelease(v);
	}
	return err;
}

// Copies the children array into *out (owned). Returns the AXError as is, or
// kAXErrorNoValue if the value is missing or not an array.
static AXError copy_children(AXUIElementRef el, CFArrayRef *out) {
	CFTypeRef v = NULL;
	AXError err = AXUIElementCopyAttributeValue(el, kAXChildrenAttribute, &v);
	if (err != kAXErrorSuccess) {
		return err;
	}
	if (v == NULL || CFGetTypeID(v) != CFArrayGetTypeID()) {
		if (v != NULL) {
			CFRelease(v);
		}
		return kAXErrorNoValue;
	}
	*out = (CFArrayRef)v;
	return kAXErrorSuccess;
}

// Sets *in_use to whether any process is recording from an input device now,
// as CoreAudio lists them (macOS 14.2 and later). It reads two properties and
// opens no device, so it needs no microphone permission. Returns WA_OK,
// WA_NO_MEMORY, or CoreAudio's error.
int wa_mic_in_use(bool *in_use) {
	*in_use = false;
	const AudioObjectPropertyAddress list = {kAudioHardwarePropertyProcessObjectList, kAudioObjectPropertyScopeGlobal,
	                                         kAudioObjectPropertyElementMain};
	UInt32 size = 0;
	OSStatus err = AudioObjectGetPropertyDataSize(kAudioObjectSystemObject, &list, 0, NULL, &size);
	if (err != kAudioHardwareNoError || size == 0) {
		return err;
	}
	AudioObjectID *processes = malloc(size);
	if (processes == NULL) {
		return WA_NO_MEMORY;
	}
	err = AudioObjectGetPropertyData(kAudioObjectSystemObject, &list, 0, NULL, &size, processes);
	const UInt32 n = size / sizeof(AudioObjectID);
	for (UInt32 i = 0; err == kAudioHardwareNoError && !*in_use && i < n; i++) {
		const AudioObjectPropertyAddress recording = {kAudioProcessPropertyIsRunningInput, kAudioObjectPropertyScopeGlobal,
		                                              kAudioObjectPropertyElementMain};
		UInt32 running = 0;
		UInt32 running_size = sizeof(running);
		err = AudioObjectGetPropertyData(processes[i], &recording, 0, NULL, &running_size, &running);
		if (err == kAudioHardwareBadObjectError) {
			err = kAudioHardwareNoError; // the process has ended since the list was read
		} else {
			*in_use = running != 0;
		}
	}
	free(processes);
	return err;
}

int wa_trusted(void) {
	return AXIsProcessTrusted() ? 1 : 0;
}

// The bundle identifier of the app whose main executable pid is running, read
// from the app bundle on disk, or NULL (owned otherwise). A main executable
// lives directly in <bundle>.app/Contents/MacOS/; helpers nested inside
// another bundle resolve to their own bundle, not the outer app's.
static CFStringRef copy_bundle_id_for_pid(pid_t pid) {
	char path[PROC_PIDPATHINFO_MAXSIZE];
	if (proc_pidpath(pid, path, sizeof(path)) <= 0) {
		return NULL;
	}
	static const char kMacOS[] = "/Contents/MacOS/";
	char *last = NULL;
	for (char *p = strstr(path, kMacOS); p != NULL; p = strstr(p + 1, kMacOS)) {
		last = p;
	}
	if (last == NULL || strchr(last + strlen(kMacOS), '/') != NULL) {
		return NULL;
	}
	*last = '\0';
	CFURLRef url = CFURLCreateFromFileSystemRepresentation(kCFAllocatorDefault, (const UInt8 *)path, (CFIndex)strlen(path), true);
	if (url == NULL) {
		return NULL;
	}
	CFBundleRef bundle = CFBundleCreate(kCFAllocatorDefault, url);
	CFRelease(url);
	if (bundle == NULL) {
		return NULL;
	}
	CFStringRef id = CFBundleGetIdentifier(bundle);
	if (id != NULL) {
		CFRetain(id);
	}
	CFRelease(bundle);
	return id;
}

pid_t wa_pid_for_bundle(const char *bundle_id) {
	CFStringRef want = CFStringCreateWithCString(kCFAllocatorDefault, bundle_id, kCFStringEncodingUTF8);
	if (want == NULL) {
		return 0;
	}
	int n = proc_listallpids(NULL, 0);
	if (n <= 0) {
		CFRelease(want);
		return 0;
	}
	n += 64; // room for processes started between the two calls
	pid_t *pids = calloc((size_t)n, sizeof(pid_t));
	if (pids == NULL) {
		CFRelease(want);
		return 0;
	}
	int got = proc_listallpids(pids, n * (int)sizeof(pid_t));
	pid_t found = 0;
	for (int i = 0; i < got && found == 0; i++) {
		if (pids[i] <= 0) {
			continue;
		}
		CFStringRef id = copy_bundle_id_for_pid(pids[i]);
		if (id != NULL) {
			if (CFEqual(id, want)) {
				found = pids[i];
			}
			CFRelease(id);
		}
	}
	free(pids);
	CFRelease(want);
	return found;
}

AXUIElementRef wa_create_app(pid_t pid, float timeout_seconds) {
	// A timeout set on an element covers that element only; set on the
	// system-wide element it becomes the process-wide default, which is what
	// covers the windows and children found from the app element.
	static dispatch_once_t once;
	dispatch_once(&once, ^{
		AXUIElementRef sys = AXUIElementCreateSystemWide();
		AXUIElementSetMessagingTimeout(sys, timeout_seconds);
		CFRelease(sys);
	});
	AXUIElementRef app = AXUIElementCreateApplication(pid);
	if (app != NULL) {
		AXUIElementSetMessagingTimeout(app, timeout_seconds);
	}
	return app;
}

void wa_release(AXUIElementRef el) {
	if (el != NULL) {
		CFRelease(el);
	}
}

int wa_first_window(AXUIElementRef app, AXUIElementRef *out) {
	CFTypeRef v = NULL;
	AXError err = AXUIElementCopyAttributeValue(app, kAXWindowsAttribute, &v);
	if (err == kAXErrorNoValue) {
		return WA_NO_WINDOW;
	}
	if (err != kAXErrorSuccess) {
		return err;
	}
	if (v == NULL || CFGetTypeID(v) != CFArrayGetTypeID()) {
		if (v != NULL) {
			CFRelease(v);
		}
		return WA_NO_WINDOW;
	}
	CFArrayRef wins = (CFArrayRef)v;
	int rc = WA_NO_WINDOW;
	if (CFArrayGetCount(wins) > 0) {
		AXUIElementRef w = (AXUIElementRef)CFArrayGetValueAtIndex(wins, 0);
		CFRetain(w);
		*out = w;
		rc = WA_OK;
	}
	CFRelease(wins);
	return rc;
}

// Sets *skip to whether the search must not descend into el. The message
// list is huge and never holds a target; buttons hold only their own labels;
// the chat lists are reached through their own identifiers, never by walking
// through them. Returns a fatal AXError, or kAXErrorSuccess.
static AXError prune(AXUIElementRef el, CFStringRef identifier, bool *skip) {
	if (identifier != NULL &&
	    (CFEqual(identifier, CFSTR("ChatMessagesTableView")) || CFEqual(identifier, CFSTR("ChatListView_TableView")) ||
	     CFEqual(identifier, CFSTR("WAArchivedChatsViewController")))) {
		*skip = true;
		return kAXErrorSuccess;
	}
	return attr_equals(el, kAXRoleAttribute, kAXButtonRole, skip);
}

// Returns WA_OK with *out set (owned), WA_NOT_FOUND, or the fatal AXError
// that ended the search.
static int walk(AXUIElementRef el, CFStringRef want, int depth, int *visited, AXUIElementRef *out) {
	if (depth > kMaxDepth) {
		return WA_NOT_FOUND;
	}
	CFArrayRef kids = NULL;
	AXError err = copy_children(el, &kids);
	if (err != kAXErrorSuccess) {
		return is_fatal(err) ? err : WA_NOT_FOUND;
	}
	int rc = WA_NOT_FOUND;
	CFIndex n = CFArrayGetCount(kids);
	for (CFIndex i = 0; i < n && rc == WA_NOT_FOUND && *visited < kMaxNodes; i++) {
		(*visited)++;
		AXUIElementRef k = (AXUIElementRef)CFArrayGetValueAtIndex(kids, i);
		CFStringRef id = NULL;
		err = copy_string_attr(k, CFSTR("AXIdentifier"), &id);
		bool skip = false;
		if (err != kAXErrorSuccess) {
			rc = err;
		} else if (id != NULL && CFEqual(id, want)) {
			// Matched before pruning, so a target that is itself a button
			// (the chat header) is still found.
			CFRetain(k);
			*out = k;
			rc = WA_OK;
		} else if ((err = prune(k, id, &skip)) != kAXErrorSuccess) {
			rc = err;
		} else if (!skip) {
			rc = walk(k, want, depth + 1, visited, out);
		}
		if (id != NULL) {
			CFRelease(id);
		}
	}
	CFRelease(kids);
	return rc;
}

int wa_find(AXUIElementRef root, const char *identifier, AXUIElementRef *out) {
	CFStringRef want = CFStringCreateWithCString(kCFAllocatorDefault, identifier, kCFStringEncodingUTF8);
	if (want == NULL) {
		return WA_BAD_TEXT;
	}
	// Probe the root once so a disabled API reports as such rather than as
	// "not found".
	CFArrayRef kids = NULL;
	AXError err = copy_children(root, &kids);
	if (err != kAXErrorSuccess) {
		CFRelease(want);
		return err == kAXErrorNoValue ? WA_NOT_FOUND : err;
	}
	CFRelease(kids);

	int visited = 0;
	int rc = walk(root, want, 0, &visited, out);
	CFRelease(want);
	return rc;
}

int wa_copy_string(AXUIElementRef el, const char *attribute, char **out) {
	CFStringRef attr = CFStringCreateWithCString(kCFAllocatorDefault, attribute, kCFStringEncodingUTF8);
	if (attr == NULL) {
		return WA_BAD_TEXT;
	}
	CFTypeRef v = NULL;
	AXError err = AXUIElementCopyAttributeValue(el, attr, &v);
	CFRelease(attr);
	if (err == kAXErrorNoValue || (err == kAXErrorSuccess && v == NULL)) {
		*out = strdup("");
		return *out == NULL ? WA_NO_MEMORY : WA_OK;
	}
	if (err != kAXErrorSuccess) {
		return err;
	}
	if (CFGetTypeID(v) != CFStringGetTypeID()) {
		CFRelease(v);
		return WA_BAD_TYPE;
	}
	char *s = copy_utf8((CFStringRef)v);
	CFRelease(v);
	if (s == NULL) {
		return WA_BAD_TEXT;
	}
	*out = s;
	return WA_OK;
}

// Sets *same to whether the message box holds exactly want; a box with no
// value counts as empty. Any other box that cannot be read as text is an
// error, never empty. Returns an AXError or WA_BAD_TYPE, or WA_OK.
static int box_holds(AXUIElementRef box, CFStringRef want, bool *same) {
	*same = false;
	CFTypeRef v = NULL;
	AXError err = AXUIElementCopyAttributeValue(box, kAXValueAttribute, &v);
	if (err == kAXErrorNoValue || (err == kAXErrorSuccess && v == NULL)) {
		*same = CFStringGetLength(want) == 0;
		return WA_OK;
	}
	if (err != kAXErrorSuccess) {
		return err;
	}
	int rc = CFGetTypeID(v) == CFStringGetTypeID() ? WA_OK : WA_BAD_TYPE;
	*same = rc == WA_OK && CFEqual(v, want);
	CFRelease(v);
	return rc;
}

// Sets the message box's text, but only if the box, read just before, still
// holds exactly was: otherwise it returns WA_BOX_CHANGED and sets nothing, so
// a key typed since the caller's own read is not written over.
int wa_set_value(AXUIElementRef el, const char *was, long was_len, const char *utf8, long len) {
	CFStringRef old = CFStringCreateWithBytes(kCFAllocatorDefault, (const UInt8 *)was, (CFIndex)was_len, kCFStringEncodingUTF8, false);
	CFStringRef s = CFStringCreateWithBytes(kCFAllocatorDefault, (const UInt8 *)utf8, (CFIndex)len, kCFStringEncodingUTF8, false);
	int rc = old == NULL || s == NULL ? WA_BAD_TEXT : WA_OK;
	bool same = false;
	if (rc == WA_OK && (rc = box_holds(el, old, &same)) == WA_OK) {
		rc = same ? AXUIElementSetAttributeValue(el, kAXValueAttribute, s) : WA_BOX_CHANGED;
	}
	if (old != NULL) {
		CFRelease(old);
	}
	if (s != NULL) {
		CFRelease(s);
	}
	return rc;
}

// Inserts text at the message box's insertion point, but only if the box, read
// just before, is empty: otherwise it returns WA_BOX_CHANGED and inserts
// nothing. Setting the selected text replaces the selection, which in an empty
// box is the insertion point. It types nothing and presses no key.
int wa_insert_text(AXUIElementRef el, const char *utf8, long len) {
	CFStringRef s = CFStringCreateWithBytes(kCFAllocatorDefault, (const UInt8 *)utf8, (CFIndex)len, kCFStringEncodingUTF8, false);
	if (s == NULL) {
		return WA_BAD_TEXT;
	}
	bool same = false;
	int rc = WA_OK;
	if ((rc = box_holds(el, CFSTR(""), &same)) == WA_OK) {
		rc = same ? AXUIElementSetAttributeValue(el, kAXSelectedTextAttribute, s) : WA_BOX_CHANGED;
	}
	CFRelease(s);
	return rc;
}

static AXError is_archive_cell(AXUIElementRef el, bool *yes) {
	return attr_equals(el, CFSTR("AXIdentifier"), CFSTR("ChatListView_archiveCell"), yes);
}

int wa_row_descriptions(AXUIElementRef list, char ***out, long *count) {
	CFArrayRef kids = NULL;
	AXError err = copy_children(list, &kids);
	if (err == kAXErrorNoValue) {
		*out = NULL;
		*count = 0;
		return WA_OK;
	}
	if (err != kAXErrorSuccess) {
		return err;
	}
	CFIndex n = CFArrayGetCount(kids);
	char **strs = calloc((size_t)(n > 0 ? n : 1), sizeof(char *));
	if (strs == NULL) {
		CFRelease(kids);
		return WA_NO_MEMORY;
	}
	long m = 0;
	int rc = WA_OK;
	for (CFIndex i = 0; i < n && rc == WA_OK; i++) {
		AXUIElementRef k = (AXUIElementRef)CFArrayGetValueAtIndex(kids, i);
		bool archive = false;
		if ((err = is_archive_cell(k, &archive)) != kAXErrorSuccess) {
			rc = err;
			break;
		}
		if (archive) {
			continue;
		}
		CFStringRef d = NULL;
		if ((err = copy_string_attr(k, kAXDescriptionAttribute, &d)) != kAXErrorSuccess) {
			rc = err;
			break;
		}
		if (d == NULL) {
			continue;
		}
		char *s = copy_utf8(d);
		CFRelease(d);
		if (s != NULL) {
			strs[m++] = s;
		}
	}
	CFRelease(kids);
	if (rc != WA_OK) {
		wa_free_strings(strs, m);
		return rc;
	}
	*out = strs;
	*count = m;
	return WA_OK;
}

void wa_free_strings(char **strs, long count) {
	if (strs == NULL) {
		return;
	}
	for (long i = 0; i < count; i++) {
		free(strs[i]);
	}
	free(strs);
}

// AXScrollToVisible has no constant in the SDK headers. It asks the app to
// scroll an element fully into view; it types nothing and presses nothing.
// pkg/draft/forbidden_test.go pins this definition.
#define WA_SCROLL_TO_VISIBLE_ACTION CFSTR("AXScrollToVisible")

// Finds the chat rows of the list (its children other than the archive cell)
// whose AXDescription equals description exactly. Sets *matches to how many
// there are and, when there is at least one, *first to the first of them
// (owned). Returns WA_OK, or an error that ended the search.
static int match_rows(AXUIElementRef list, const char *description, AXUIElementRef *first, int *matches) {
	*first = NULL;
	*matches = 0;
	CFStringRef want = CFStringCreateWithCString(kCFAllocatorDefault, description, kCFStringEncodingUTF8);
	if (want == NULL) {
		return WA_BAD_TEXT;
	}
	CFArrayRef kids = NULL;
	AXError err = copy_children(list, &kids);
	if (err != kAXErrorSuccess) {
		CFRelease(want);
		return err == kAXErrorNoValue ? WA_OK : err;
	}
	int rc = WA_OK;
	CFIndex n = CFArrayGetCount(kids);
	for (CFIndex i = 0; i < n; i++) {
		AXUIElementRef k = (AXUIElementRef)CFArrayGetValueAtIndex(kids, i);
		bool archive = false;
		bool eq = false;
		if ((err = is_archive_cell(k, &archive)) != kAXErrorSuccess ||
		    (!archive && (err = attr_equals(k, kAXDescriptionAttribute, want, &eq)) != kAXErrorSuccess)) {
			rc = err;
			break;
		}
		if (!archive && eq) {
			if (*first == NULL) {
				CFRetain(k);
				*first = k;
			}
			(*matches)++;
		}
	}
	CFRelease(kids);
	CFRelease(want);
	if (rc != WA_OK && *first != NULL) {
		CFRelease(*first);
		*first = NULL;
	}
	return rc;
}

int wa_press_row(AXUIElementRef list, const char *description) {
	AXUIElementRef match = NULL;
	int matches = 0;
	int rc = match_rows(list, description, &match, &matches);
	if (rc != WA_OK) {
		return rc;
	}
	if (matches == 0) {
		rc = WA_NOT_FOUND;
	} else if (matches > 1) {
		// Two visible chats share the name; pressing either could open
		// the wrong one.
		rc = WA_AMBIGUOUS;
	} else {
		rc = AXUIElementPerformAction(match, kAXPressAction);
	}
	if (match != NULL) {
		CFRelease(match);
	}
	return rc;
}

int wa_scroll_row(AXUIElementRef list, const char *description) {
	AXUIElementRef match = NULL;
	int matches = 0;
	int rc = match_rows(list, description, &match, &matches);
	if (rc != WA_OK) {
		return rc;
	}
	if (matches == 0) {
		return WA_NOT_FOUND;
	}
	// Scrolling opens nothing, so a name shared by two rows is no hazard
	// here: the first is scrolled into view. (WhatsApp exposes the selected
	// chat's row twice, as two elements with one frame.)
	rc = AXUIElementPerformAction(match, WA_SCROLL_TO_VISIBLE_ACTION);
	CFRelease(match);
	return rc;
}

// Sets *yes to whether the label of el, with U+200E (left-to-right mark) and
// surrounding whitespace removed, equals "Archived". Returns a fatal AXError,
// or kAXErrorSuccess.
static AXError labelled_archived(AXUIElementRef el, bool *yes) {
	*yes = false;
	CFStringRef attrs[] = {kAXDescriptionAttribute, kAXTitleAttribute};
	for (size_t i = 0; i < sizeof(attrs) / sizeof(attrs[0]) && !*yes; i++) {
		CFStringRef v = NULL;
		AXError err = copy_string_attr(el, attrs[i], &v);
		if (err != kAXErrorSuccess) {
			return err;
		}
		if (v == NULL) {
			continue;
		}
		CFMutableStringRef m = CFStringCreateMutableCopy(kCFAllocatorDefault, 0, v);
		CFRelease(v);
		if (m == NULL) {
			continue;
		}
		const UniChar lrm = 0x200E;
		CFStringRef mark = CFStringCreateWithCharacters(kCFAllocatorDefault, &lrm, 1);
		if (mark != NULL) {
			CFStringFindAndReplace(m, mark, CFSTR(""), CFRangeMake(0, CFStringGetLength(m)), 0);
			CFRelease(mark);
		}
		CFStringTrimWhitespace(m);
		*yes = CFEqual(m, CFSTR("Archived"));
		CFRelease(m);
	}
	return kAXErrorSuccess;
}

// Sets *yes to whether el offers AXPress. Returns a fatal AXError, or
// kAXErrorSuccess.
static AXError has_press(AXUIElementRef el, bool *yes) {
	*yes = false;
	CFArrayRef names = NULL;
	AXError err = AXUIElementCopyActionNames(el, &names);
	if (err != kAXErrorSuccess || names == NULL) {
		return is_fatal(err) ? err : kAXErrorSuccess;
	}
	*yes = CFArrayContainsValue(names, CFRangeMake(0, CFArrayGetCount(names)), kAXPressAction);
	CFRelease(names);
	return kAXErrorSuccess;
}

// Depth-first search under the archive cell for a pressable element labelled
// "Archived". The cell is small, so nothing is pruned. Returns WA_OK with
// *out set (owned), WA_NOT_FOUND, or the fatal AXError that ended it.
static int find_archived(AXUIElementRef el, int depth, AXUIElementRef *out) {
	if (depth > kMaxDepth) {
		return WA_NOT_FOUND;
	}
	CFArrayRef kids = NULL;
	AXError err = copy_children(el, &kids);
	if (err != kAXErrorSuccess) {
		return is_fatal(err) ? err : WA_NOT_FOUND;
	}
	int rc = WA_NOT_FOUND;
	CFIndex n = CFArrayGetCount(kids);
	for (CFIndex i = 0; i < n && rc == WA_NOT_FOUND; i++) {
		AXUIElementRef k = (AXUIElementRef)CFArrayGetValueAtIndex(kids, i);
		bool labelled = false;
		bool pressable = false;
		if ((err = labelled_archived(k, &labelled)) != kAXErrorSuccess) {
			rc = err;
		} else if (labelled && (err = has_press(k, &pressable)) != kAXErrorSuccess) {
			rc = err;
		} else if (labelled && pressable) {
			CFRetain(k);
			*out = k;
			rc = WA_OK;
		} else {
			rc = find_archived(k, depth + 1, out);
		}
	}
	CFRelease(kids);
	return rc;
}

int wa_press_archived(AXUIElementRef list) {
	CFArrayRef kids = NULL;
	AXError err = copy_children(list, &kids);
	if (err != kAXErrorSuccess) {
		return err == kAXErrorNoValue ? WA_NOT_FOUND : err;
	}
	AXUIElementRef target = NULL;
	int rc = WA_NOT_FOUND;
	CFIndex n = CFArrayGetCount(kids);
	for (CFIndex i = 0; i < n && rc == WA_NOT_FOUND; i++) {
		AXUIElementRef k = (AXUIElementRef)CFArrayGetValueAtIndex(kids, i);
		bool archive = false;
		if ((err = is_archive_cell(k, &archive)) != kAXErrorSuccess) {
			rc = err;
		} else if (archive) {
			rc = find_archived(k, 0, &target);
		}
	}
	CFRelease(kids);
	if (rc != WA_OK) {
		return rc;
	}
	rc = AXUIElementPerformAction(target, kAXPressAction);
	CFRelease(target);
	return rc;
}

// Returns the index of the archived chats' Back button among the n children of
// one navigation bar, or -1: the first child with the identifier BackButton
// that offers AXPress, provided the bar also has an AXHeading labelled
// "Archived". Pure, so tests can check each part of the rule.
long wa_pick_archived_back(const wa_bar_item *items, long n) {
	bool heading = false;
	long back = -1;
	for (long i = 0; i < n; i++) {
		heading = heading || (items[i].heading && items[i].labeled);
		if (back < 0 && items[i].back && items[i].pressable) {
			back = i;
		}
	}
	return heading ? back : -1;
}

// Sets *out (owned) to the Back button of the navigation bar el that
// wa_pick_archived_back chooses; otherwise leaves *out NULL. Returns a fatal
// AXError, or kAXErrorSuccess.
static AXError archived_back_in_bar(AXUIElementRef el, AXUIElementRef *out) {
	*out = NULL;
	CFArrayRef kids = NULL;
	AXError err = copy_children(el, &kids);
	if (err != kAXErrorSuccess) {
		return is_fatal(err) ? err : kAXErrorSuccess;
	}
	CFIndex n = CFArrayGetCount(kids);
	wa_bar_item *items = calloc(n > 0 ? (size_t)n : 1, sizeof(wa_bar_item));
	if (items == NULL) {
		CFRelease(kids);
		return kAXErrorSuccess;
	}
	for (CFIndex i = 0; i < n && err == kAXErrorSuccess; i++) {
		AXUIElementRef k = (AXUIElementRef)CFArrayGetValueAtIndex(kids, i);
		wa_bar_item *it = &items[i];
		if ((err = attr_equals(k, kAXRoleAttribute, CFSTR("AXHeading"), &it->heading)) != kAXErrorSuccess ||
		    (it->heading && (err = labelled_archived(k, &it->labeled)) != kAXErrorSuccess) ||
		    (err = attr_equals(k, CFSTR("AXIdentifier"), CFSTR("BackButton"), &it->back)) != kAXErrorSuccess ||
		    (it->back && (err = has_press(k, &it->pressable)) != kAXErrorSuccess)) {
			break;
		}
	}
	if (err == kAXErrorSuccess) {
		long i = wa_pick_archived_back(items, (long)n);
		if (i >= 0) {
			AXUIElementRef back = (AXUIElementRef)CFArrayGetValueAtIndex(kids, i);
			CFRetain(back);
			*out = back;
		}
	}
	free(items);
	CFRelease(kids);
	return err;
}

// Depth-first search for the archived chats' Back button: one inside a
// navigation bar (identifier WDSNavigationBar) as archived_back_in_bar
// describes. The message list and the chat lists are not searched. Returns
// WA_OK with *out set (owned), WA_NOT_FOUND, or the fatal AXError that ended
// it.
static int find_archived_back(AXUIElementRef el, int depth, AXUIElementRef *out) {
	if (depth > kMaxDepth) {
		return WA_NOT_FOUND;
	}
	CFArrayRef kids = NULL;
	AXError err = copy_children(el, &kids);
	if (err != kAXErrorSuccess) {
		return is_fatal(err) ? err : WA_NOT_FOUND;
	}
	int rc = WA_NOT_FOUND;
	CFIndex n = CFArrayGetCount(kids);
	for (CFIndex i = 0; i < n && rc == WA_NOT_FOUND; i++) {
		AXUIElementRef k = (AXUIElementRef)CFArrayGetValueAtIndex(kids, i);
		CFStringRef id = NULL;
		bool skip = false;
		if ((err = copy_string_attr(k, CFSTR("AXIdentifier"), &id)) != kAXErrorSuccess) {
			rc = err;
		} else if (id != NULL && CFEqual(id, CFSTR("WDSNavigationBar"))) {
			AXUIElementRef back = NULL;
			if ((err = archived_back_in_bar(k, &back)) != kAXErrorSuccess) {
				rc = err;
			} else if (back != NULL) {
				*out = back;
				rc = WA_OK;
			}
		} else if ((err = prune(k, id, &skip)) != kAXErrorSuccess) {
			rc = err;
		} else if (!skip) {
			rc = find_archived_back(k, depth + 1, out);
		}
		if (id != NULL) {
			CFRelease(id);
		}
	}
	CFRelease(kids);
	return rc;
}

int wa_press_archived_back(AXUIElementRef window) {
	AXUIElementRef back = NULL;
	int rc = find_archived_back(window, 0, &back);
	if (rc != WA_OK) {
		return rc;
	}
	rc = AXUIElementPerformAction(back, kAXPressAction);
	CFRelease(back);
	return rc;
}

// Counts the elements below el whose AXIdentifier is ChatBar_SendButton,
// keeping the first in *first (owned). It prunes as walk does: the message
// list and the chat lists are not searched and buttons are not descended into,
// but a target that is itself a button is still counted. Returns WA_OK, or the
// fatal AXError that ended the search.
static int count_send(AXUIElementRef el, int depth, int *visited, int *matches, AXUIElementRef *first) {
	if (depth > kMaxDepth) {
		return WA_OK;
	}
	CFArrayRef kids = NULL;
	AXError err = copy_children(el, &kids);
	if (err != kAXErrorSuccess) {
		return is_fatal(err) ? err : WA_OK;
	}
	int rc = WA_OK;
	CFIndex n = CFArrayGetCount(kids);
	for (CFIndex i = 0; i < n && rc == WA_OK && *visited < kMaxNodes; i++) {
		(*visited)++;
		AXUIElementRef k = (AXUIElementRef)CFArrayGetValueAtIndex(kids, i);
		CFStringRef id = NULL;
		bool skip = false;
		if ((err = copy_string_attr(k, CFSTR("AXIdentifier"), &id)) != kAXErrorSuccess) {
			rc = err;
		} else if (id != NULL && CFEqual(id, CFSTR("ChatBar_SendButton"))) {
			if (*first == NULL) {
				CFRetain(k);
				*first = k;
			}
			(*matches)++;
		} else if ((err = prune(k, id, &skip)) != kAXErrorSuccess) {
			rc = err;
		} else if (!skip) {
			rc = count_send(k, depth + 1, visited, matches, first);
		}
		if (id != NULL) {
			CFRelease(id);
		}
	}
	CFRelease(kids);
	return rc;
}

// Reads, pressing nothing, what wa_press_send would find: how many elements
// carry the send button's identifier, whether the search stopped at the node
// limit, and whether the first is a button that offers AXPress. The sender
// polls it after setting the text, because the button may appear only once
// WhatsApp has noticed the text, and so a failure says which of these broke.
int wa_send_button_state(AXUIElementRef window, int *matches, int *truncated, int *is_button, int *pressable) {
	AXUIElementRef first = NULL;
	int visited = 0;
	int found = 0;
	bool button = false;
	bool press = false;
	int rc = count_send(window, 0, &visited, &found, &first);
	if (rc == WA_OK && first != NULL && (rc = attr_equals(first, kAXRoleAttribute, kAXButtonRole, &button)) == kAXErrorSuccess) {
		rc = has_press(first, &press);
	}
	if (first != NULL) {
		CFRelease(first);
	}
	*matches = found;
	*truncated = visited >= kMaxNodes;
	*is_button = button;
	*pressable = press;
	return rc;
}

// Presses WhatsApp's send button: the one element in the window with the
// identifier ChatBar_SendButton, which must have the button role and offer
// AXPress. No other element is ever chosen: none found, two found, a walk cut
// short by the node limit, or one that is not a pressable button returns
// WA_NOT_FOUND or WA_AMBIGUOUS, pressing nothing. *pressed is set to 1 just before the press action is performed, so
// the caller can tell an error that happened before it (nothing pressed) from
// one returned by the press itself (it may have been pressed).
//
// The search for the button takes a while, so the message box is read once
// more straight before the press: unless it holds exactly the text, a key was
// typed meanwhile, and it returns WA_BOX_CHANGED, pressing nothing.
int wa_press_send(AXUIElementRef window, AXUIElementRef box, const char *utf8, long len, int *pressed) {
	*pressed = 0;
	CFStringRef text = CFStringCreateWithBytes(kCFAllocatorDefault, (const UInt8 *)utf8, (CFIndex)len, kCFStringEncodingUTF8, false);
	if (text == NULL) {
		return WA_BAD_TEXT;
	}
	AXUIElementRef button = NULL;
	int matches = 0;
	int visited = 0;
	int rc = count_send(window, 0, &visited, &matches, &button);
	bool is_button = false;
	bool pressable = false;
	bool same = false;
	// A walk cut short by the node limit cannot show the button is the only
	// one, so it counts as ambiguous.
	if (rc == WA_OK && visited >= kMaxNodes) {
		rc = WA_AMBIGUOUS;
	} else if (rc == WA_OK && matches == 0) {
		rc = WA_NOT_FOUND;
	} else if (rc == WA_OK && matches > 1) {
		rc = WA_AMBIGUOUS;
	} else if (rc == WA_OK && (rc = attr_equals(button, kAXRoleAttribute, kAXButtonRole, &is_button)) == kAXErrorSuccess &&
	           (rc = has_press(button, &pressable)) == kAXErrorSuccess &&
	           (rc = box_holds(box, text, &same)) == WA_OK) {
		if (!same) {
			rc = WA_BOX_CHANGED;
		} else if (!is_button || !pressable) {
			rc = WA_NOT_FOUND;
		} else {
			*pressed = 1;
			rc = AXUIElementPerformAction(button, kAXPressAction);
		}
	}
	if (button != NULL) {
		CFRelease(button);
	}
	CFRelease(text);
	return rc;
}

// Reads a true-or-false attribute into *flag. Returns a fatal AXError, or
// kAXErrorSuccess.
static AXError read_flag(AXUIElementRef el, CFStringRef attr, int *flag) {
	*flag = WA_FLAG_UNKNOWN;
	CFTypeRef v = NULL;
	AXError err = AXUIElementCopyAttributeValue(el, attr, &v);
	if (err != kAXErrorSuccess || v == NULL) {
		return is_fatal(err) ? err : kAXErrorSuccess;
	}
	if (CFGetTypeID(v) == CFBooleanGetTypeID()) {
		*flag = CFBooleanGetValue((CFBooleanRef)v) ? WA_FLAG_YES : WA_FLAG_NO;
	}
	CFRelease(v);
	return kAXErrorSuccess;
}

// Reads the state of WhatsApp's window, changing nothing. What was read
// before an error stays in *out; the rest reads as unknown.
int wa_window_state(AXUIElementRef app, AXUIElementRef window, wa_window_info *out) {
	out->windows = 0;
	out->hidden = out->minimized = out->full_screen = out->main = out->focused = WA_FLAG_UNKNOWN;
	CFTypeRef wins = NULL;
	AXError err = AXUIElementCopyAttributeValue(app, kAXWindowsAttribute, &wins);
	if (err == kAXErrorSuccess && wins != NULL) {
		if (CFGetTypeID(wins) == CFArrayGetTypeID()) {
			out->windows = CFArrayGetCount((CFArrayRef)wins);
		}
		CFRelease(wins);
	} else if (is_fatal(err)) {
		return err;
	}
	if ((err = read_flag(app, kAXHiddenAttribute, &out->hidden)) != kAXErrorSuccess ||
	    (err = read_flag(window, kAXMinimizedAttribute, &out->minimized)) != kAXErrorSuccess ||
	    (err = read_flag(window, CFSTR("AXFullScreen"), &out->full_screen)) != kAXErrorSuccess ||
	    (err = read_flag(window, kAXMainAttribute, &out->main)) != kAXErrorSuccess) {
		return err;
	}
	return read_flag(window, kAXFocusedAttribute, &out->focused);
}

// Reads whether the message box has the keyboard focus within WhatsApp.
int wa_box_focused(AXUIElementRef box, int *flag) {
	return read_flag(box, kAXFocusedAttribute, flag);
}

// Limits of the search around the message box: how many parents up it goes,
// and how many elements it lists.
enum { kNearLevels = 4, kNearItems = 60 };

// Owned UTF-8 copy of a string attribute, or NULL if el lacks it. Returns a
// fatal AXError, or kAXErrorSuccess.
static AXError copy_utf8_attr(AXUIElementRef el, CFStringRef attr, char **out) {
	*out = NULL;
	CFStringRef s = NULL;
	AXError err = copy_string_attr(el, attr, &s);
	if (s != NULL) {
		*out = copy_utf8(s);
		CFRelease(s);
	}
	return err;
}

// Lists the elements below el, depth first, reading only the role and the
// identifier of each: never a label, a title or a value, which hold names and
// text. It descends where walk does, so not into the message list, the chat
// lists or buttons. skip, when not NULL, is a child of el already listed.
static AXError list_near(AXUIElementRef el, AXUIElementRef skip, int up, int depth, wa_near_item *items, long *count, bool *cut) {
	if (depth > kMaxDepth) {
		*cut = true;
		return kAXErrorSuccess;
	}
	CFArrayRef kids = NULL;
	AXError err = copy_children(el, &kids);
	if (err != kAXErrorSuccess) {
		return is_fatal(err) ? err : kAXErrorSuccess;
	}
	CFIndex n = CFArrayGetCount(kids);
	for (CFIndex i = 0; i < n && err == kAXErrorSuccess; i++) {
		AXUIElementRef k = (AXUIElementRef)CFArrayGetValueAtIndex(kids, i);
		if (skip != NULL && CFEqual(k, skip)) {
			continue;
		}
		if (*count >= kNearItems) {
			*cut = true;
			break;
		}
		wa_near_item *it = &items[(*count)++];
		it->up = up;
		CFStringRef id = NULL;
		bool stop = false;
		if ((err = copy_utf8_attr(k, kAXRoleAttribute, &it->role)) == kAXErrorSuccess &&
		    (err = copy_string_attr(k, CFSTR("AXIdentifier"), &id)) == kAXErrorSuccess) {
			it->identifier = id != NULL ? copy_utf8(id) : NULL;
			err = prune(k, id, &stop);
		}
		if (id != NULL) {
			CFRelease(id);
		}
		if (err == kAXErrorSuccess && !stop) {
			err = list_near(k, NULL, up, depth + 1, items, count, cut);
		}
	}
	CFRelease(kids);
	return err;
}

// Copies the parent of el into *out (owned), or sets it to NULL if el has none.
// Returns a fatal AXError, or kAXErrorSuccess.
static AXError copy_parent(AXUIElementRef el, AXUIElementRef *out) {
	*out = NULL;
	CFTypeRef v = NULL;
	AXError err = AXUIElementCopyAttributeValue(el, kAXParentAttribute, &v);
	if (err != kAXErrorSuccess || v == NULL) {
		return is_fatal(err) ? err : kAXErrorSuccess;
	}
	if (CFGetTypeID(v) != CFGetTypeID(el)) {
		CFRelease(v);
		return kAXErrorSuccess;
	}
	*out = (AXUIElementRef)v;
	return kAXErrorSuccess;
}

// Lists the elements around the message box, nearest first, reading only
// roles and identifiers and changing nothing: first the others below its
// parent, then the others below that one's parent, and so on, up to
// kNearLevels parents, the window, or kNearItems elements (*cut says the list
// was cut short). It is for the log line that says what stood where the send
// button should have been. *out (owned, see wa_free_near) and *count hold
// what was listed even when it returns the error that ended the search.
int wa_near_composer(AXUIElementRef window, wa_near_item **out, long *count, bool *cut) {
	*out = NULL;
	*count = 0;
	*cut = false;
	AXUIElementRef from = NULL;
	int rc = wa_find(window, "ChatBar_ComposerTextView", &from);
	if (rc != WA_OK) {
		return rc;
	}
	wa_near_item *items = calloc(kNearItems, sizeof(wa_near_item));
	if (items == NULL) {
		CFRelease(from);
		return WA_NO_MEMORY;
	}
	*out = items;
	AXError err = kAXErrorSuccess;
	for (int up = 1; up <= kNearLevels && err == kAXErrorSuccess && !*cut && !CFEqual(from, window); up++) {
		AXUIElementRef parent = NULL;
		err = copy_parent(from, &parent);
		if (parent == NULL) {
			break;
		}
		err = list_near(parent, from, up, 0, items, count, cut);
		CFRelease(from);
		from = parent;
	}
	CFRelease(from);
	return err;
}

void wa_free_near(wa_near_item *items, long count) {
	if (items == NULL) {
		return;
	}
	for (long i = 0; i < count; i++) {
		free(items[i].role);
		free(items[i].identifier);
	}
	free(items);
}
