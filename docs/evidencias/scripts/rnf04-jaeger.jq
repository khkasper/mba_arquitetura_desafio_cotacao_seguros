
# RNF-04 and control comparison over the Jaeger /api/traces export.
# Telemetry: docs/sad.md:196,218,351-358 at commit f2c5bb43235c3e43186dd4d1d1403eadf5f58368.
# Usage:
#   jq -f rnf04-jaeger.jq export.json
#   jq --slurpfile descoberta descoberta.json -f rnf04-jaeger.jq export.json
# Optional arguments:
#   --arg modo limite     -> print only load_start_us and load_end_us
#   --arg root_cache_attr cache.result
#   --argjson loadgen_p95_ms 202

def tag($k): [.tags[]? | select(.key == $k) | .value] | first;
def yes($k): tag($k) as $v | ($v == true or $v == "true");

# Nearest rank: base/cmd/loadgen/report.go:86-95.
def p95:
  sort as $s
  | ($s | length) as $n
  | if $n == 0 then null
    else (((95 * $n + 99) / 100) | floor) as $r
    | $s[(if $r < 1 then 1 else $r end) - 1]
    end;

def requests($attr):
  [ (.data // [])[] as $t
    | ($t.spans // []) as $spans
    | $spans[]
    | select(.operationName == "POST /quotes")
    | select((tag("span.kind") // "server") == "server")
    | . as $root
    # Outgoing partner HTTP spans (docs/sad.md:196,218,357,383).
    | [$spans[] | select(
          (tag("span.kind") == "client")
          or (.operationName != "POST /quotes" and (.operationName | test("^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)( |$)")))
          or (.operationName | startswith("HTTP "))
          or ((.processID) as $pid | ((($t.processes // {})[$pid] // {}).serviceName // "") | startswith("partner-"))
          or (.operationName != "POST /quotes" and any(.tags[]?; .key == "http.request.method" or .key == "http.method"))
      )] as $out
    # Internal spans per partner exist on cache hits too (docs/sad.md:218,358).
    | [$spans[] | select(.operationName == "resilience.quote")] as $rq
    | [$rq[] | select(tag("cache.result") == "hit") | (tag("partner") // .spanID)] | unique as $hits
    | [$rq[] | select(yes("circuit_breaker.short_circuited") or tag("partner.outcome") == "rejected")] as $rejected
    | ($root | tag($attr)) as $cache
    | {
        traceID: $t.traceID,
        start: $root.startTime,
        end: ($root.startTime + $root.duration),
        duration_us: $root.duration,
        status: ($root | tag("http.response.status_code") // tag("http.status_code")),
        has_root_attr: any($root.tags[]?; .key == $attr),
        root_cache: $cache,
        root_hit: ($cache == "all_hit"),
        hits: ($hits | length),
        outgoing: ($out | length),
        short_circuits: (($rejected | length) + (if (($root | tag("circuit_breaker.short_circuited_count") // 0) != 0) then 1 else 0 end)),
        # Additional consistency check against contradictory traces (design decision).
        child_conflict: any($rq[]; ((tag("cache.result")) as $c | $c == "miss" or $c == "skipped"))
      }
  ]
  | unique_by(.traceID)
  | sort_by(.start);

def boundary:
  if length < 210 then
    error("incomplete export: \(length) root spans POST /quotes; expected 210 (10 baseline + 200 load). Collect again before make down.")
  elif length > 210 then
    error("export has \(length) root spans POST /quotes; expected 210. There are extra requests or another run; start over.")
  else
    . as $all
    | [range(0; 10) | select($all[.].end > $all[. + 1].start)] as $overlap
    | if ($overlap | length) > 0 then
        error("the first 10 requests are not sequential; it is not safe to separate the baseline from the load.")
      else
        {load_start_us: $all[10].start, load_end_us: ([$all[10:][].end] | max), last_baseline_end_us: $all[9].end}
      end
  end;


(if $ARGS.named | has("root_cache_attr") then $ARGS.named.root_cache_attr else "cache.result" end) as $root_cache_attr |
(if $ARGS.named | has("modo") then $ARGS.named.modo else "analise" end) as $modo |
(if $ARGS.named | has("loadgen_p95_ms") then $ARGS.named.loadgen_p95_ms else null end) as $loadgen_p95_ms |
(if $ARGS.named | has("descoberta") then $ARGS.named.descoberta else [] end) as $descoberta |
($root_cache_attr // "cache.result") as $attr |
. as $input |
if $attr != "cache.result" then
  error("unsupported root cache attribute: \($attr); expected cache.result (docs/sad.md:352)")
elif ($input.errors // null) != null and (($input.errors | length) > 0) then
  error("Jaeger returned an error: \($input.errors | tostring)")
elif ($input.data | type) != "array" then
  error("JSON without the Jaeger data list")
elif ($input.data | length) >= 1000 then
  error("the export reached limit=1000; it may be truncated")
else
  ($input | requests($attr)) as $reqs |
  (if ($descoberta | length) > 0 then ($descoberta[0] | requests($attr)) else $reqs end) as $source |
  ($source | boundary) as $b |
  if $modo == "limite" then $b
  else
    [$reqs[] | select(.start >= $b.load_start_us and .start <= $b.load_end_us)] as $load |
    ([$load[] | select(.has_root_attr | not)] | length) as $missing |
    [$load[] | . as $r |
      (($r.status == 200) and ($r.outgoing == 0) and ($r.short_circuits == 0)
        and ($r.child_conflict | not) and $r.root_hit) as $full |
      . + {full_cache: $full}
    ] as $class |
    [$class[] | select(.full_cache)] as $full |
    [$class[] | select((.full_cache | not) and .root_cache == "partial")] as $partial |
    [$class[] | select((.full_cache | not) and .root_hit)] as $inconsistent |
    [$class[] | select((.full_cache | not) and (.root_cache != "partial") and (.root_hit | not))] as $none |
    ($full | length) as $n |
    (($full | map(.duration_us) | p95 | if . == null then null else . / 1000 end)) as $cache_p95 |
    (($load | map(.duration_us) | p95 | if . == null then null else . / 1000 end)) as $all_p95 |
    {
      fase: {
        metodo: "11th root span POST /quotes, in microseconds, after checking the 10 sequential baseline requests",
        fim_ultimo_baseline_us: $b.last_baseline_end_us,
        inicio_carga_us: $b.load_start_us,
        fim_carga_us: $b.load_end_us,
        traces_no_arquivo: ($input.data | length),
        baseline_no_arquivo: ([$reqs[] | select(.start < $b.load_start_us)] | length),
        n_carga: ($load | length)
      },
      rnf04: {
        criterio_cache: "root span POST /quotes with \($attr)=all_hit, HTTP 200, no outgoing partner HTTP spans and no short-circuits",
        n: $n,
        hits_parciais_excluidos: ($partial | length),
        sem_hit_excluidos: ($none | length),
        all_hit_inconsistentes_excluidos: ($inconsistent | length),
        aviso_telemetria: (
          if $missing > 0 then "WARNING: \($missing) load-phase root spans lack \($attr); these traces are not counted (expected for the baseline, which has no cache)"
          else "none" end),
        p95_ms: ($cache_p95 | if . == null then null else (. * 1000 | round) / 1000 end),
        alvo_ms: 100,
        resultado: (if $cache_p95 == null then "no data" elif $cache_p95 <= 100 then "within target" else "outside target" end),
        aviso: (if $n < 20 then "WARNING: n=\($n) < 20; low-robustness result" else "no sample warning" end)
      },
      controle: (
        if $loadgen_p95_ms == null then
          {n_traces_carga: ($load | length), p95_span_raiz_ms: ($all_p95 | if . == null then null else (. * 1000 | round) / 1000 end)}
        else
          (if $all_p95 == null then null else (($all_p95 - $loadgen_p95_ms) | if . < 0 then -. else . end) end) as $diff |
          ([10, ($loadgen_p95_ms * 0.10)] | max) as $tol |
          {
            n_traces_carga: ($load | length),
            p95_loadgen_ms: $loadgen_p95_ms,
            p95_span_raiz_ms: ($all_p95 | if . == null then null else (. * 1000 | round) / 1000 end),
            diferenca_ms: ($diff | if . == null then null else (. * 1000 | round) / 1000 end),
            tolerancia_ms: (($tol * 1000 | round) / 1000),
            resultado: (if ($load | length) != 200 then "WARNING: incomplete load phase"
                        elif $diff != null and $diff <= $tol then "control within tolerance"
                        else "WARNING: difference above tolerance" end)
          }
        end
      ),
      aviso_coleta: (if ($load | length) != 200 then "WARNING: the load phase has \($load | length) traces; expected 200" else "none" end)
    }
  end
end
