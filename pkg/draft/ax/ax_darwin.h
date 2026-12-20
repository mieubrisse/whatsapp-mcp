// C side of package ax. Every function that returns an AXUIElementRef or a
// char* hands ownership to the caller: release elements with wa_release and
// strings with free.

#ifndef WA_AX_DARWIN_H
#define WA_AX_DARWIN_H

#include <ApplicationServices/ApplicationServices.h>
#include <stdbool.h>

// Status codes beyond AXError's own (which are all negative).
enum {
	WA_OK = 0,
	WA_NO_WINDOW = 1,
	WA_NOT_FOUND = 2,
	WA_BAD_TYPE = 3,
	WA_BAD_TEXT = 4,
	WA_AMBIGUOUS = 5,
	WA_NO_MEMORY = 6,
};

int wa_trusted(void);
pid_t wa_pid_for_bundle(const char *bundle_id);

AXUIElementRef wa_create_app(pid_t pid, float timeout_seconds);
void wa_release(AXUIElementRef el);

int wa_first_window(AXUIElementRef app, AXUIElementRef *out);
int wa_find(AXUIElementRef root, const char *identifier, AXUIElementRef *out);

int wa_copy_string(AXUIElementRef el, const char *attribute, char **out);
int wa_set_value(AXUIElementRef el, const char *utf8, long len);

int wa_row_descriptions(AXUIElementRef list, char ***out, long *count);
void wa_free_strings(char **strs, long count);
int wa_press_row(AXUIElementRef list, const char *description);
int wa_scroll_row(AXUIElementRef list, const char *description);
int wa_press_archived(AXUIElementRef list);
int wa_press_archived_back(AXUIElementRef window);
int wa_press_send(AXUIElementRef window, int *pressed);
int wa_send_button_state(AXUIElementRef window, int *matches, int *truncated, int *is_button, int *pressable);

// What archived_back_in_bar reads from each child of a navigation bar.
typedef struct {
	bool heading;   // role AXHeading
	bool labeled;   // description or title "Archived"
	bool back;      // identifier BackButton
	bool pressable; // offers AXPress
} wa_bar_item;

long wa_pick_archived_back(const wa_bar_item *items, long n);

#endif
