// TypeScript for the parser of QuickJS. Where a type may stand the parser calls one of these to read
// past it, so the code runs as written and every line and column is the file's own. The rules are
// those of the TypeScript compiler. quickjs-amalgam.c includes this file, and aqt-rig.patch holds
// the calls. A function returns -1 after it threw a SyntaxError.

static int ts_type(JSParseState *s, bool no_condition);

static bool ts_word(JSParseState *s, const char *word) {
  size_t len = strlen(word);
  return token_is_ident(s->token.val) && (size_t)(s->buf_ptr - s->token.ptr) == len && !memcmp(s->token.ptr, word, len);
}

static bool ts_any_word(JSParseState *s, const char *const *words) {
  for (; *words; words++)
    if (ts_word(s, *words)) return true;
  return false;
}

// Forgets the SyntaxError of a guess. Anything else, such as no memory, ends the parse, and so does
// one that set `ts_failed` itself.
static int ts_forget(JSParseState *s) {
  JSContext *ctx = s->ctx;
  if (!JS_HasException(ctx)) return 0;
  JSValue thrown = JS_GetException(ctx);
  if (!s->ts_failed && JS_IsObject(thrown) && JS_VALUE_GET_OBJ(thrown)->shape->proto == JS_VALUE_GET_OBJ(ctx->native_error_proto[JS_SYNTAX_ERROR])) {
    JS_FreeValue(ctx, thrown);
    return 0;
  }
  JS_Throw(ctx, thrown);
  s->ts_failed = true;
  return -1;
}

// Goes back to where a guess began.
static int ts_undo(JSParseState *s, const JSParsePos *pos) { return ts_forget(s) || js_parse_seek_token(s, pos) ? -1 : 0; }

// The token after this one. A line that ends before it counts as '\n' when `same_line` is set.
static int ts_peek(JSParseState *s, bool same_line) {
  JSParsePos pos;
  js_parse_get_pos(s, &pos);
  int next = next_token(s) ? TOK_EOF : same_line && s->got_lf ? '\n' : s->token.val;
  return ts_undo(s, &pos) ? TOK_EOF : next;
}

// A name, which a word that the language keeps for itself is not.
static bool ts_is_name(int token) { return token == TOK_IDENT || token == TOK_USING || (token >= TOK_IMPLEMENTS && token <= TOK_AWAIT); }

static bool ts_name_next(JSParseState *s) { return ts_is_name(ts_peek(s, true)); }

static bool ts_names_member(int token) {
  return token_is_ident(token) || token == '[' || token == TOK_STRING || token == TOK_NUMBER || token == TOK_PRIVATE_NAME;
}

static bool ts_at_angle(JSParseState *s) { return s->is_ts && (s->token.val == '<' || s->token.val == TOK_SHL); }

// Takes the first character of the token alone, as the first `>` of `>>`.
static int ts_take_char(JSParseState *s) {
  s->buf_ptr = s->token.ptr + 1;
  return next_token(s);
}

// Goes on in a template after the `}` that ends one of its values.
static int ts_template_part(JSParseState *s) {
  free_token(s, &s->token);
  s->got_lf = false;
  s->last_line_num = s->token.line_num;
  s->last_col_num = s->token.col_num;
  return js_parse_template_part(s, s->buf_ptr);
}

// Reads past a bracket or a template with all it holds, which is no regular expression.
static int ts_brackets(JSParseState *s) {
  char open[256];
  size_t depth = 0;
  do {
    if (depth == sizeof open) return js_parse_error(s, "brackets are nested too deeply");
    int token = s->token.val;
    if (token == '}' && depth && open[depth - 1] == '`') {
      if (ts_template_part(s)) return -1;
      depth--;
      token = TOK_TEMPLATE;
    }
    switch (token) {
    case '(': open[depth++] = ')'; break;
    case '[': open[depth++] = ']'; break;
    case '{': open[depth++] = '}'; break;
    case ')':
    case ']':
    case '}':
      if (!depth || open[depth - 1] != token) return js_parse_expect(s, TOK_EOF);
      depth--;
      break;
    case TOK_TEMPLATE:
      if (s->token.u.str.sep != '`') open[depth++] = '`';
      break;
    case TOK_EOF: return js_parse_error(s, "Unexpected end of input");
    }
    if (next_token(s)) return -1;
  } while (depth);
  return 0;
}

// In an expression `a<b>=c` compares, so there the list ends only at a `>` of its own.
static int ts_type_args(JSParseState *s, bool in_expression) {
  do {
    if (ts_take_char(s) || ts_type(s, false)) return -1;
  } while (s->token.val == ',');
  if (in_expression ? s->token.val != '>' : *s->token.ptr != '>') return js_parse_error(s, "expecting '>'");
  return ts_take_char(s);
}

static int ts_type_params(JSParseState *s) {
  do {
    if (ts_take_char(s)) return -1;
    if (*s->token.ptr == '>') break;
    if (!token_is_ident(s->token.val)) return js_parse_error(s, "type parameter expected");
    do { // `const`, `in` and `out` stand before the name
      if (next_token(s)) return -1;
    } while (token_is_ident(s->token.val) && s->token.val != TOK_EXTENDS);
    if (s->token.val == TOK_EXTENDS && (next_token(s) || ts_type(s, false))) return -1;
    if (s->token.val == '=' && (next_token(s) || ts_type(s, false))) return -1;
  } while (s->token.val == ',');
  if (*s->token.ptr != '>') return js_parse_error(s, "expecting '>'");
  return ts_take_char(s);
}

// `T`, `x is T`, `asserts x` or `asserts x is T`
static int ts_return_type(JSParseState *s) {
  JSParsePos pos;
  js_parse_get_pos(s, &pos);
  bool asserts = ts_word(s, "asserts");
  if (token_is_ident(s->token.val)) {
    if (next_token(s)) return -1;
    bool is = ts_word(s, "is") && !s->got_lf;
    if (asserts && !is && !s->got_lf && (ts_is_name(s->token.val) || s->token.val == TOK_THIS)) {
      if (next_token(s)) return -1;
      is = ts_word(s, "is") && !s->got_lf;
      if (!is) return 0;
    }
    if (is) return next_token(s) || ts_type(s, false) ? -1 : 0;
    if (js_parse_seek_token(s, &pos)) return -1;
  }
  return ts_type(s, false);
}

// `: T` after a name that is bound, with the `?` or `!` before it.
static int ts_annotation(JSParseState *s) {
  if (!s->is_ts) return 0;
  if ((s->token.val == '?' || s->token.val == '!') && next_token(s)) return -1;
  if (s->token.val != ':') return 0;
  return next_token(s) || ts_type(s, false) ? -1 : 0;
}

static int ts_return_annotation(JSParseState *s) {
  if (!s->is_ts || s->token.val != ':') return 0;
  return next_token(s) || ts_return_type(s) ? -1 : 0;
}

// The type parameters and parameters of a function that has no body
static int ts_params(JSParseState *s) {
  if (ts_at_angle(s) && ts_type_params(s)) return -1;
  if (s->token.val != '(') return js_parse_expect(s, '(');
  do {
    if (next_token(s)) return -1;
    if (s->token.val == ')') break;
    if (s->token.val == TOK_ELLIPSIS && next_token(s)) return -1;
    if (s->token.val == '{' || s->token.val == '[') {
      if (ts_brackets(s)) return -1;
    } else if (!token_is_ident(s->token.val)) {
      return js_parse_error(s, "parameter expected");
    } else if (next_token(s)) {
      return -1;
    }
    if (ts_annotation(s)) return -1;
  } while (s->token.val == ',');
  return js_parse_expect(s, ')');
}

static int ts_function_type(JSParseState *s) {
  return ts_params(s) || js_parse_expect(s, TOK_ARROW) || ts_return_type(s) ? -1 : 0;
}

// Whether the parenthesis opens the parameters of a function type and not a type.
static int ts_opens_params(JSParseState *s) {
  JSParsePos pos;
  js_parse_get_pos(s, &pos);
  if (next_token(s)) return -1;
  bool params = s->token.val == ')' || s->token.val == TOK_ELLIPSIS;
  if (!params) {
    bool pattern = s->token.val == '{' || s->token.val == '[';
    if (pattern ? ts_brackets(s) : token_is_ident(s->token.val) && next_token(s)) return -1;
    int next = s->token.val;
    if (next == ')') {
      if (next_token(s)) return -1;
      params = s->token.val == TOK_ARROW;
    } else {
      params = next == ':' || next == ',' || next == '?' || next == '=';
    }
  }
  return js_parse_seek_token(s, &pos) ? -1 : params;
}

// `[a?: T, ...b: U[]]`
static int ts_tuple(JSParseState *s) {
  do {
    if (next_token(s)) return -1;
    if (s->token.val == ']') break;
    if (s->token.val == TOK_ELLIPSIS && next_token(s)) return -1;
    JSParsePos pos;
    js_parse_get_pos(s, &pos);
    bool named = token_is_ident(s->token.val);
    if (named) {
      if (next_token(s) || (s->token.val == '?' && next_token(s))) return -1;
      named = s->token.val == ':';
      if (named ? next_token(s) : js_parse_seek_token(s, &pos)) return -1;
    }
    if (ts_type(s, false) || (s->token.val == '?' && next_token(s))) return -1;
  } while (s->token.val == ',');
  return js_parse_expect(s, ']');
}

// Reads past the `[K in T as U]` of a mapped type. Returns 0, with nothing read, when there is none.
static int ts_mapped_key(JSParseState *s) {
  JSParsePos pos;
  js_parse_get_pos(s, &pos);
  if ((s->token.val == '+' || s->token.val == '-') && next_token(s)) return -1;
  if (ts_word(s, "readonly") && next_token(s)) return -1;
  if (s->token.val == '[') {
    if (next_token(s)) return -1;
    if (token_is_ident(s->token.val) && ts_peek(s, false) == TOK_IN) {
      if (next_token(s) || next_token(s) || ts_type(s, false)) return -1;
      if (ts_word(s, "as") && (next_token(s) || ts_type(s, false))) return -1;
      if (js_parse_expect(s, ']')) return -1;
      return (s->token.val == '+' || s->token.val == '-') && next_token(s) ? -1 : 1;
    }
  }
  return js_parse_seek_token(s, &pos);
}

// The name of a member, with the words before it. `[` holds a name of its own or an index.
static int ts_member_name(JSParseState *s) {
  static const char *const ANY_LINE[] = {"get", "set", NULL}, *const SAME_LINE[] = {"readonly", "async", "accessor", NULL};
  while ((ts_any_word(s, ANY_LINE) && ts_names_member(ts_peek(s, false))) || (ts_any_word(s, SAME_LINE) && ts_names_member(ts_peek(s, true))))
    if (next_token(s)) return -1;
  if (!ts_names_member(s->token.val)) return js_parse_error(s, "name expected");
  return s->token.val == '[' ? ts_brackets(s) : next_token(s);
}

// `{ a?: T; b(): U; [key: string]: V }`
static int ts_object_type(JSParseState *s) {
  if (next_token(s)) return -1;
  while (s->token.val != '}') {
    int mapped = ts_mapped_key(s);
    if (mapped < 0) return -1;
    int next = s->token.val == TOK_NEW ? ts_peek(s, false) : 0;
    if ((next == '(' || next == '<') && next_token(s)) return -1;
    if (!mapped && s->token.val != '(' && !ts_at_angle(s) && (ts_member_name(s) || (s->token.val == '?' && next_token(s)))) return -1;
    if (s->token.val == '(' || ts_at_angle(s) ? ts_params(s) || ts_return_annotation(s) : ts_annotation(s)) return -1;
    if (s->token.val == ',' || s->token.val == ';') {
      if (next_token(s)) return -1;
    } else if (s->token.val != '}' && !s->got_lf) {
      return js_parse_expect(s, '}');
    }
  }
  return next_token(s);
}

static int ts_template_type(JSParseState *s) {
  while (s->token.u.str.sep != '`') {
    if (next_token(s) || ts_type(s, false)) return -1;
    if (s->token.val != '}') return js_parse_expect(s, '}');
    if (ts_template_part(s)) return -1;
  }
  return next_token(s);
}

// `import("x", { with: {} })`, from the parenthesis
static int ts_import_type(JSParseState *s) {
  if (js_parse_expect(s, '(') || ts_type(s, false)) return -1;
  if (s->token.val == ',' && next_token(s)) return -1;
  if (s->token.val == '{' && ts_brackets(s)) return -1;
  return js_parse_expect(s, ')');
}

static int ts_type_operand(JSParseState *s, bool no_condition) {
  static const char *const OPERATORS[] = {"keyof", "unique", "readonly", NULL};
  static const char *const BUILT_IN[] = {"any", "unknown", "never", "object", "string", "number", "bigint", "boolean", "symbol", "undefined", NULL};
  while (ts_any_word(s, OPERATORS))
    if (next_token(s)) return -1;
  if (ts_word(s, "infer") && ts_name_next(s)) {
    if (next_token(s) || next_token(s)) return -1;
    if (s->token.val != TOK_EXTENDS) return 0;
    JSParsePos pos;
    js_parse_get_pos(s, &pos);
    if (next_token(s) || ts_type(s, true)) return -1;
    // `infer U extends V ?` is a condition on U, unless it stands where none may.
    return !no_condition && s->token.val == '?' ? js_parse_seek_token(s, &pos) : 0;
  }
  bool named = false, takes_args = !ts_any_word(s, BUILT_IN);
  switch (s->token.val) {
  case '(':
    if (next_token(s) || ts_type(s, false) || js_parse_expect(s, ')')) return -1;
    break;
  case '[':
    if (ts_tuple(s)) return -1;
    break;
  case '{':
    if (ts_object_type(s)) return -1;
    break;
  case TOK_TEMPLATE:
    if (ts_template_type(s)) return -1;
    break;
  case '-':
    if (next_token(s)) return -1;
    if (s->token.val != TOK_NUMBER) return js_parse_error(s, "type expected");
  // fall through
  case TOK_NUMBER:
  case TOK_STRING:
  case TOK_NULL:
  case TOK_TRUE:
  case TOK_FALSE:
  case TOK_VOID:
  case TOK_THIS:
    if (next_token(s)) return -1;
    break;
  case TOK_TYPEOF:
    if (next_token(s)) return -1;
    if (!token_is_ident(s->token.val)) return js_parse_error(s, "name expected");
    named = takes_args = true;
    break;
  default:
    if (s->token.val != TOK_IMPORT && !ts_is_name(s->token.val)) return js_parse_error(s, "type expected");
    named = true;
  }
  if (named) {
    bool imported = s->token.val == TOK_IMPORT;
    if (next_token(s) || (imported && ts_import_type(s))) return -1;
    while (s->token.val == '.') {
      if (next_token(s) || next_token(s)) return -1;
      takes_args = true;
    }
    if (takes_args && ts_at_angle(s) && !s->got_lf && ts_type_args(s, false)) return -1;
  }
  while (s->token.val == '[' && !s->got_lf) {
    if (next_token(s) || (s->token.val != ']' && ts_type(s, false)) || js_parse_expect(s, ']')) return -1;
  }
  return 0;
}

static int ts_type(JSParseState *s, bool no_condition) {
  if (js_check_stack_overflow(s->ctx->rt, 1000)) return JS_ThrowStackOverflow(s->ctx), -1;
  if (ts_at_angle(s)) return ts_function_type(s);
  if (ts_word(s, "abstract") && ts_peek(s, true) == TOK_NEW && next_token(s)) return -1;
  if (s->token.val == TOK_NEW) return next_token(s) ? -1 : ts_function_type(s);
  if (s->token.val == '(') {
    int params = ts_opens_params(s);
    if (params) return params < 0 ? -1 : ts_function_type(s);
  }
  if ((s->token.val == '|' || s->token.val == '&') && next_token(s)) return -1;
  for (;;) {
    if (ts_type_operand(s, no_condition)) return -1;
    if (s->token.val != '|' && s->token.val != '&') break;
    if (next_token(s)) return -1;
  }
  if (no_condition || s->got_lf || s->token.val != TOK_EXTENDS) return 0;
  if (next_token(s) || ts_type(s, true) || js_parse_expect(s, '?') || ts_type(s, false) || js_parse_expect(s, ':')) return -1;
  return ts_type(s, false);
}

// What may stand between the name of a member and its parameters or value.
static int ts_after_name(JSParseState *s, bool in_class) {
  if (!s->is_ts) return 0;
  if (in_class && (s->token.val == '?' || s->token.val == '!') && next_token(s)) return -1;
  return ts_at_angle(s) ? ts_type_params(s) : 0;
}

// Whether the `:` of `a ? (b): c => d : e` comes, which makes `(b): c => d` a function. Without it the
// `:` after `(b)` is the one of the condition. The body is parsed into a function that is thrown away.
static bool ts_condition_goes_on(JSParseState *s) {
  if (next_token(s)) return false;
  if (s->token.val == '{') return js_parse_skip_parens(s, NULL, false, true) == ':';
  if (s->ts_trials == 8) {
    s->ts_failed = true;
    return js_parse_error(s, "arrow functions in conditions are nested too deeply"), false;
  }
  JSFunctionDef *outer = s->cur_func;
  JSFunctionDef *fd = js_new_function_def(s->ctx, outer, false, true, s->filename, s->token.line_num, s->token.col_num);
  if (!fd) return false;
  fd->new_target_allowed = outer->new_target_allowed;
  fd->super_call_allowed = outer->super_call_allowed;
  fd->super_allowed = outer->super_allowed;
  fd->arguments_allowed = outer->arguments_allowed;
  fd->func_type = JS_PARSE_FUNC_ARROW;
  fd->func_kind = JS_FUNC_ASYNC;
  fd->in_function_body = true;
  s->cur_func = fd;
  s->ts_trials++;
  push_scope(s);
  fd->body_scope = fd->scope_level;
  s->ts_in_condition = true;
  bool goes_on = !js_parse_assign_expr(s) && s->token.val == ':';
  s->ts_trials--;
  s->cur_func = outer;
  js_free_function_def(s->ctx, fd);
  return goes_on;
}

// Whether `: T =>` follows the parenthesis just read. The caller goes back to its start.
static bool ts_arrow_after_type(JSParseState *s) {
  bool in_condition = s->ts_in_condition;
  bool arrow = !ts_return_annotation(s) && s->token.val == TOK_ARROW && !s->got_lf && (!in_condition || ts_condition_goes_on(s));
  s->ts_in_condition = in_condition;
  return !ts_forget(s) && arrow;
}

// Reads past the type parameters of an arrow function. Returns 0, with nothing read, when there is none.
static int ts_arrow_params(JSParseState *s) {
  if (!ts_at_angle(s)) return 0;
  JSParsePos pos;
  js_parse_get_pos(s, &pos);
  if (!ts_type_params(s) && s->token.val == '(' && js_parse_skip_parens_token(s, NULL, true) == TOK_ARROW) return 1;
  return ts_undo(s, &pos);
}

static bool ts_starts_expression(int token) {
  switch (token) {
  case TOK_IDENT: case TOK_PRIVATE_NAME: case TOK_NUMBER: case TOK_STRING: case TOK_NULL: case TOK_TRUE: case TOK_FALSE:
  case TOK_THIS: case TOK_SUPER: case TOK_NEW: case TOK_FUNCTION: case TOK_CLASS: case TOK_IMPORT: case TOK_TYPEOF:
  case TOK_VOID: case TOK_DELETE: case TOK_AWAIT: case TOK_YIELD: case TOK_LET: case TOK_STATIC: case TOK_INC: case TOK_DEC:
  case TOK_DIV_ASSIGN: case '[': case '{': case '!': case '~': case '@':
    return true;
  }
  return false;
}

// Reads past the `<T>` of `f<T>(x)`. Returns 0, with nothing read, when the `<` compares.
static int ts_call_type_args(JSParseState *s) {
  JSParsePos pos;
  js_parse_get_pos(s, &pos);
  if (!ts_type_args(s, true)) {
    int next = s->token.val;
    if (next == '(' || next == TOK_TEMPLATE) return 1;
    bool compares = next == '<' || next == '>' || next == '+' || next == '-';
    if (!compares && (s->got_lf || ts_word(s, "as") || ts_word(s, "satisfies") || !ts_starts_expression(next))) return 1;
  }
  return ts_undo(s, &pos);
}

// `<T>` before a value, with the `<` as the token.
static int ts_assertion(JSParseState *s) {
  if (ts_take_char(s) || (s->token.val == TOK_CONST ? next_token(s) : ts_type(s, false))) return -1;
  return *s->token.ptr == '>' ? ts_take_char(s) : js_parse_error(s, "expecting '>'");
}

// `as T` and `satisfies T` after a value. Returns 1 when there were any.
static int ts_casts(JSParseState *s) {
  int casts = 0;
  for (; s->is_ts && !s->got_lf && (ts_word(s, "as") || ts_word(s, "satisfies")); casts = 1)
    if (next_token(s) || (s->token.val == TOK_CONST ? next_token(s) : ts_type(s, false))) return -1;
  return casts;
}

// After a cast an operator that binds tighter takes the whole value before it: `a + b as T * c` is
// `(a + b) * c`.
static int ts_after_casts(JSParseState *s, int parse_flags) {
  while (s->token.val == TOK_POW) {
    if (next_token(s) || js_parse_unary(s, PF_POW_ALLOWED)) return -1;
    emit_op(s, OP_pow);
  }
  for (int level = 1; level < 4; level++)
    if (js_parse_expr_binary(s, level, parse_flags | PF_TS_HAS_OPERAND)) return -1;
  return 0;
}

// What a pattern or a loop assigns to, which may stand in a cast.
static int ts_target(JSParseState *s) {
  while (ts_at_angle(s))
    if (ts_assertion(s)) return -1;
  return js_parse_left_hand_side_expr(s) || ts_casts(s) < 0 ? -1 : 0;
}

static int ts_class_heritage(JSParseState *s) {
  if (ts_at_angle(s) && ts_type_args(s, false)) return -1;
  if (!s->is_ts || !ts_word(s, "implements")) return 0;
  do {
    if (next_token(s) || ts_type(s, false)) return -1;
  } while (s->token.val == ',');
  return 0;
}

// Whether the token stands before the name of a class member or parameter, and is no name itself.
static bool ts_is_modifier(JSParseState *s) {
  static const char *const MODIFIERS[] = {"public", "private", "protected", "readonly", "override", "abstract", "declare", NULL};
  bool is_static = s->token.val == TOK_STATIC;
  if (!is_static && !ts_any_word(s, MODIFIERS)) return false;
  int next = ts_peek(s, !is_static);
  return ts_names_member(next) || next == '{' || next == '*';
}

static int ts_modifiers(JSParseState *s) {
  while (s->is_ts && s->token.val != TOK_STATIC && ts_is_modifier(s))
    if (next_token(s)) return -1;
  return 0;
}

static bool ts_statement_ends(JSParseState *s) {
  return s->token.val == ';' || s->token.val == '}' || s->token.val == TOK_EOF || s->got_lf;
}

// Reads past a member that has no code. Returns 0 somewhere in it when it has some.
static int ts_signature(JSParseState *s, bool may_be_field) {
  if (s->token.val == '*' && next_token(s)) return -1;
  if (ts_member_name(s) || ((s->token.val == '?' || s->token.val == '!') && next_token(s))) return -1;
  if (s->token.val == '(' || ts_at_angle(s)) {
    if (ts_params(s) || ts_return_annotation(s)) return -1;
  } else if (!may_be_field) {
    return 0;
  } else if (ts_annotation(s)) {
    return -1;
  }
  if (s->token.val == '{' || !ts_statement_ends(s)) return 0;
  return js_parse_expect_semi(s) ? -1 : 1;
}

// `[key: string]: T` in a class
static int ts_index_signature(JSParseState *s) {
  JSParsePos pos;
  js_parse_get_pos(s, &pos);
  if (next_token(s)) return -1;
  bool index = token_is_ident(s->token.val) && ts_peek(s, false) == ':';
  if (js_parse_seek_token(s, &pos)) return -1;
  if (!index) return 0;
  return ts_brackets(s) || ts_annotation(s) || js_parse_expect_semi(s) ? -1 : 1;
}

// Returns 1 after it read past a class member that has no code: an overload, or one that is abstract
// or declared. Otherwise it leaves the parser at the member, with the modifiers before `static` read.
static int ts_class_member(JSParseState *s) {
  if (!s->is_ts) return 0;
  JSParsePos pos;
  js_parse_get_pos(s, &pos);
  bool no_code = false;
  while (ts_is_modifier(s)) {
    no_code |= ts_word(s, "abstract") || ts_word(s, "declare");
    if (next_token(s)) return -1;
  }
  int skipped = s->token.val == '[' ? ts_index_signature(s) : 0;
  if (!skipped) skipped = ts_signature(s, no_code);
  if (skipped > 0) return 1;
  if (no_code) return skipped < 0 ? -1 : js_parse_error(s, "a member that is abstract or declared has no code");
  return ts_undo(s, &pos) ? -1 : ts_modifiers(s);
}

// `this: T` declares no parameter, and `private x: T` declares one that is a field too.
static int ts_parameter(JSParseState *s) {
  if (!s->is_ts) return 0;
  if (ts_is_modifier(s)) return js_parse_error(s, "a parameter property has code of its own; assign the field in the constructor");
  if (s->token.val != TOK_THIS) return 0;
  if (next_token(s) || ts_annotation(s)) return -1;
  if (s->token.val != ')' && js_parse_expect(s, ',')) return -1;
  return 1;
}

// Reads past a function without a body. Returns 0, with nothing read, when it has one.
static int ts_overload(JSParseState *s) {
  JSParsePos pos;
  js_parse_get_pos(s, &pos);
  if (s->token.val != TOK_FUNCTION && next_token(s)) return -1; // async
  if (next_token(s) || (s->token.val == '*' && next_token(s))) return -1;
  if (token_is_ident(s->token.val) && next_token(s)) return -1;
  if (!ts_params(s) && !ts_return_annotation(s) && s->token.val != '{' && ts_statement_ends(s)) return js_parse_expect_semi(s) ? -1 : 1;
  return ts_undo(s, &pos);
}

static int ts_statement(JSParseState *s);

static int ts_declared_class(JSParseState *s) {
  if (next_token(s)) return -1;
  if (s->token.val != TOK_EXTENDS && !ts_word(s, "implements") && s->token.val != '{' && next_token(s)) return -1;
  if (ts_at_angle(s) && ts_type_params(s)) return -1;
  if (s->token.val == TOK_EXTENDS) {
    if (next_token(s)) return -1;
    while (s->token.val != '{' && s->token.val != TOK_EOF && !ts_word(s, "implements")) {
      bool open = s->token.val == '(' || s->token.val == '[';
      if (open ? ts_brackets(s) : ts_at_angle(s) ? ts_type_args(s, false) : next_token(s)) return -1;
    }
  }
  if (ts_class_heritage(s)) return -1;
  if (s->token.val != '{') return js_parse_expect(s, '{');
  return ts_brackets(s) ? -1 : 1;
}

static int ts_declare(JSParseState *s) {
  if (next_token(s)) return -1;
  int token = s->token.val;
  if (token == TOK_VAR || token == TOK_LET || token == TOK_CONST) {
    if (next_token(s)) return -1;
    while (s->token.val != TOK_ENUM) {
      if (s->token.val == '{' || s->token.val == '[' ? ts_brackets(s) : next_token(s)) return -1;
      if (ts_annotation(s)) return -1;
      if (s->token.val == '=' && (next_token(s) || ts_type(s, false))) return -1;
      if (s->token.val != ',') return js_parse_expect_semi(s) ? -1 : 1;
      if (next_token(s)) return -1;
    }
  }
  if (ts_word(s, "type") || ts_word(s, "interface") || token == TOK_FUNCTION || ts_word(s, "async")) return ts_statement(s);
  if (ts_word(s, "abstract") && next_token(s)) return -1;
  if (s->token.val == TOK_CLASS) return ts_declared_class(s);
  // An enum, a namespace or a module, or `global`
  bool global = ts_word(s, "global");
  if (next_token(s)) return -1;
  if (s->token.val == TOK_STRING) {
    if (next_token(s)) return -1;
    if (s->token.val != '{') return js_parse_expect_semi(s) ? -1 : 1;
  } else if (!global) {
    do {
      if (!token_is_ident(s->token.val)) return js_parse_error(s, "name expected");
      if (next_token(s)) return -1;
    } while (s->token.val == '.' && !next_token(s));
  }
  if (s->token.val != '{') return js_parse_expect(s, '{');
  return ts_brackets(s) ? -1 : 1;
}

// Returns 1 after it read past a statement that has no code, and 0 at one that has some.
static int ts_statement(JSParseState *s) {
  if (!s->is_ts || !token_is_ident(s->token.val)) return 0;
  if (s->token.val == TOK_FUNCTION || (ts_word(s, "async") && ts_peek(s, true) == TOK_FUNCTION)) return ts_overload(s);
  if (s->token.val == TOK_ENUM || (s->token.val == TOK_CONST && ts_peek(s, false) == TOK_ENUM))
    return js_parse_error(s, "an enum has code of its own; use an object with `as const`");
  if (ts_word(s, "abstract")) return ts_peek(s, true) == TOK_CLASS ? next_token(s) : 0;
  if (ts_word(s, "declare")) {
    int next = ts_peek(s, true);
    bool declares = ts_is_name(next) || next == TOK_VAR || next == TOK_CONST || next == TOK_FUNCTION || next == TOK_CLASS || next == TOK_ENUM;
    return declares ? ts_declare(s) : 0;
  }
  bool alias = ts_word(s, "type"), space = ts_word(s, "namespace") || ts_word(s, "module");
  if ((!alias && !space && !ts_word(s, "interface")) || !ts_name_next(s)) return 0;
  if (space) return js_parse_error(s, "a namespace has code of its own; use a module");
  if (next_token(s) || next_token(s) || (ts_at_angle(s) && ts_type_params(s))) return -1;
  if (alias) return js_parse_expect(s, '=') || ts_type(s, false) || js_parse_expect_semi(s) ? -1 : 1;
  if (s->token.val == TOK_EXTENDS) {
    do {
      if (next_token(s) || ts_type(s, false)) return -1;
    } while (s->token.val == ',');
  }
  if (s->token.val != '{') return js_parse_expect(s, '{');
  return ts_object_type(s) ? -1 : 1;
}

// Reads past the `from "x"` of an import or export of types, and the end of the statement.
static int ts_from(JSParseState *s, bool may_lack) {
  if (ts_word(s, "from") && (!may_lack || !s->got_lf || ts_peek(s, false) == TOK_STRING)) {
    if (next_token(s)) return -1;
    if (s->token.val != TOK_STRING) return js_parse_error(s, "string expected");
    if (next_token(s) || (s->token.val == TOK_WITH && (next_token(s) || ts_brackets(s)))) return -1;
  } else if (!may_lack) {
    return js_parse_error(s, "from clause expected");
  }
  return js_parse_expect_semi(s) ? -1 : 1;
}

// `*` or `* as x`
static int ts_star(JSParseState *s) {
  if (next_token(s)) return -1;
  return ts_word(s, "as") && (next_token(s) || next_token(s)) ? -1 : 0;
}

// Both return 1 after they read past a statement that loads nothing, from the token after `import`
// or `export`.
static int ts_import(JSParseState *s) {
  if (!s->is_ts || s->token.val != TOK_IDENT) return 0;
  int next = ts_peek(s, false);
  if (next == '=') return js_parse_error(s, "`import x = ` has code of its own; use an ES import");
  if (!ts_word(s, "type") || next == ',') return 0;
  JSParsePos pos;
  js_parse_get_pos(s, &pos);
  if (next_token(s)) return -1;
  if (ts_word(s, "from") && ts_peek(s, false) == TOK_STRING) return js_parse_seek_token(s, &pos);
  if (s->token.val == '{' ? ts_brackets(s) : s->token.val == '*' ? ts_star(s) : next_token(s)) return -1;
  if (s->token.val != '=') return ts_from(s, false);
  if (next_token(s) || ts_type(s, false) || (s->token.val == '(' && ts_brackets(s))) return -1; // require("x")
  return js_parse_expect_semi(s) ? -1 : 1;
}

static int ts_export(JSParseState *s) {
  if (!s->is_ts) return 0;
  if (s->token.val == '=') return js_parse_error(s, "`export =` is not of a module; use export default");
  if (s->token.val == TOK_IMPORT) return js_parse_error(s, "`import x = ` has code of its own; use an ES import");
  if (ts_word(s, "as")) { // namespace X
    if (next_token(s) || next_token(s) || next_token(s)) return -1;
    return js_parse_expect_semi(s) ? -1 : 1;
  }
  int next = ts_word(s, "type") ? ts_peek(s, false) : 0;
  if (next == '{') return next_token(s) || ts_brackets(s) ? -1 : ts_from(s, true);
  if (next == '*') return next_token(s) || ts_star(s) ? -1 : ts_from(s, false);
  return ts_statement(s);
}

// `export default` before an interface, an overload or an abstract class. Any other word starts a value.
static int ts_export_default(JSParseState *s) {
  bool declares = s->token.val == TOK_FUNCTION || ts_word(s, "async") || ts_word(s, "abstract") || ts_word(s, "interface");
  return declares ? ts_statement(s) : 0;
}

// Reads past `type X` and `type X as Y` in the braces of an import or export. `type` is a name itself
// in `{ type }`, `{ type as x }` and `{ type as as }`.
static int ts_specifier(JSParseState *s) {
  if (!s->is_ts || !ts_word(s, "type")) return 0;
  JSParsePos pos;
  js_parse_get_pos(s, &pos);
  int words = 0;
  bool renamed = false;
  while (s->token.val != ',' && s->token.val != '}') {
    if (s->token.val != TOK_STRING && !token_is_ident(s->token.val)) return js_parse_error(s, "identifier or string expected");
    if (++words == 2) renamed = ts_word(s, "as");
    if (next_token(s)) return -1;
  }
  bool name = words == 1 || (words == 3 && renamed);
  return name ? js_parse_seek_token(s, &pos) : 1;
}
