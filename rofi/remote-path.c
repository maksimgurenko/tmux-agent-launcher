// Rofi mode for the launcher's remote folder picker. The launcher owns peer
// configuration, credentials, validation and folder matching.
#include <gio/gio.h>
#include <string.h>
#include <rofi/mode-private.h>

// Exported by Rofi, used by its own asynchronous list modes.
extern void rofi_view_reload(void);

static gchar **rows;
static guint count, debounce;
static gboolean suggestion_failed;
static gchar *message, *query;
static GSubprocess *request;

static void clear_rows(void) {
    g_clear_pointer(&rows, g_strfreev);
    count = 0;
}

static void set_message(const char *text) {
    g_free(message);
    message = g_markup_escape_text(text, -1);
}

static void cancel_lookup(void) {
    if (debounce) {
        g_source_remove(debounce);
        debounce = 0;
    }
    if (request) {
        g_subprocess_force_exit(request);
        g_clear_object(&request);
    }
}

static void suggestions_ready(GObject *source, GAsyncResult *result, gpointer unused) {
    (void)unused;
    GSubprocess *child = G_SUBPROCESS(source);
    g_autofree gchar *output = NULL, *detail = NULL;
    g_autoptr(GError) error = NULL;
    gboolean ok = g_subprocess_communicate_utf8_finish(child, result, &output, &detail, &error);
    if (child != request) return; // Superseded request, possibly for the same text.
    g_clear_object(&request);
    clear_rows();
    if (!ok || !g_subprocess_get_successful(child)) {
        suggestion_failed = TRUE;
        set_message(error ? error->message : g_strchomp(detail));
    } else {
        // Spaces at the end of a folder name are significant.
        gsize length = strlen(output);
        if (length && output[length - 1] == '\n') output[length - 1] = '\0';
        rows = g_strsplit(output, "\n", -1);
        count = g_strv_length(rows);
        set_message(count ? "Tab completes · / lists folders · Enter selects" : "No matching folders");
    }
    rofi_view_reload();
}

static gboolean start_lookup(gpointer unused) {
    (void)unused;
    debounce = 0;
    g_autoptr(GError) error = NULL;
    request = g_subprocess_new(G_SUBPROCESS_FLAGS_STDOUT_PIPE | G_SUBPROCESS_FLAGS_STDERR_PIPE,
                               &error, "./launcher", "__remote-folder", "suggest", query, NULL);
    if (request) {
        g_subprocess_communicate_utf8_async(request, NULL, NULL, suggestions_ready, NULL);
    } else {
        suggestion_failed = TRUE;
        set_message(error->message);
        rofi_view_reload();
    }
    return G_SOURCE_REMOVE;
}

static void edit(const gchar *text) {
    cancel_lookup();
    clear_rows();
    g_free(query);
    query = g_strdup(text);
    suggestion_failed = FALSE;
    set_message("Looking up folders…");
    debounce = g_timeout_add(65, start_lookup, NULL);
}

static int init(G_GNUC_UNUSED Mode *mode) {
    edit("");
    return TRUE;
}

static void destroy(G_GNUC_UNUSED Mode *mode) {
    cancel_lookup();
    clear_rows();
    g_clear_pointer(&query, g_free);
    g_clear_pointer(&message, g_free);
}

static ModeMode event(G_GNUC_UNUSED Mode *mode, int action, char **input, unsigned int selected) {
    const char *text = *input ? *input : "";
    if (action & MENU_CUSTOM_COMMAND) {
        if (g_strcmp0(text, query)) edit(text);
        return RELOAD_DIALOG;
    }
    if (!(action & (MENU_OK | MENU_CUSTOM_INPUT))) return MODE_EXIT;
    // A keystroke, a stale highlighted row and Enter can arrive together.
    const char *path = (action & MENU_OK) && selected < count && !g_strcmp0(text, query)
                     ? rows[selected] : text;
    if (!*path || suggestion_failed) {
        edit(text);
        return RELOAD_DIALOG;
    }
    cancel_lookup();
    g_autoptr(GError) error = NULL;
    g_autofree gchar *detail = NULL;
    g_autoptr(GSubprocess) child = g_subprocess_new(G_SUBPROCESS_FLAGS_STDERR_PIPE, &error,
                                    "./launcher", "__remote-folder", "resolve", path, NULL);
    if (child && g_subprocess_communicate_utf8(child, NULL, NULL, NULL, &detail, &error)
              && g_subprocess_get_successful(child)) {
        return MODE_EXIT;
    }
    set_message(error ? error->message : g_strchomp(detail));
    return RELOAD_DIALOG;
}

static unsigned int num_entries(G_GNUC_UNUSED const Mode *mode) {
    return count;
}

static char *display(G_GNUC_UNUSED const Mode *mode, unsigned int i, G_GNUC_UNUSED int *state,
                     G_GNUC_UNUSED GList **attrs, int want) {
    return want && i < count ? g_strdup(rows[i]) : NULL;
}

static int match(G_GNUC_UNUSED const Mode *mode, G_GNUC_UNUSED rofi_int_matcher **tokens, unsigned int i) {
    return i < count; // The folder service already applied the current prefix.
}

static char *get_message(G_GNUC_UNUSED const Mode *mode) {
    return g_strdup(message);
}

G_MODULE_EXPORT Mode mode = {
    .abi_version = ABI_VERSION, .name = "TalPath", .type = MODE_TYPE_SWITCHER,
    ._init = init, ._destroy = destroy, ._result = event, ._get_num_entries = num_entries,
    ._get_display_value = display, ._token_match = match, ._get_message = get_message,
};
