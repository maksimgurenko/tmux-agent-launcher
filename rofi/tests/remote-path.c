// Drive the same Rofi callbacks without a compositor. The Go test holds the
// first HTTP request open until the mode supersedes it.
#include <gio/gio.h>
#include <rofi/mode-private.h>

extern Mode mode;
void rofi_view_reload(void) {}

static void pump(void) {
    while (g_main_context_iteration(NULL, FALSE)) {}
    g_usleep(1000);
}

int main(void) {
    char *input = "old";
    g_assert_true(mode._init(&mode));
    mode._result(&mode, MENU_CUSTOM_COMMAND, &input, 0);
    gint64 deadline = g_get_monotonic_time() + 3 * G_TIME_SPAN_SECOND;
    while (!g_file_test("old-request-started", G_FILE_TEST_EXISTS)) {
        g_assert_true(g_get_monotonic_time() < deadline);
        pump();
    }
    input = "new";
    mode._result(&mode, MENU_CUSTOM_COMMAND, &input, 0);
    while (mode._get_num_entries(&mode) == 0) {
        g_assert_true(g_get_monotonic_time() < deadline);
        pump();
    }
    g_autofree char *row = mode._get_display_value(&mode, 0, NULL, NULL, TRUE);
    g_assert_cmpstr(row, ==, "new folder ");
    g_assert_cmpint(mode._result(&mode, MENU_OK, &input, 0), ==, MODE_EXIT);
    mode._destroy(&mode);
    return 0;
}
