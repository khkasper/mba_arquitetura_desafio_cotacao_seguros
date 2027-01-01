# PII review. Removes or masks sensitive data while keeping trace timings and technical IDs.
def sensitive:
  ascii_downcase
  | test("cpf|cnpj|plate|placa|document|documento|quote[_ .-]?id|birth|nascimento|driver|email|e-mail|telefone|phone|authorization|cookie|password|senha|secret|token|cache[_ .-]?key|redis[_ .-]?key|^client\\.address$|^network\\.peer\\.address$");

def cleanstr:
  gsub("quote:v[0-9]+:[^\" ,;}]+"; "[REMOVED]")
  | gsub("partner-(slow|flaky|degrading)-[0-9A-Fa-f]{8,}"; "[QUOTE_ID_REMOVED]")
  | gsub("(?<![0-9A-Za-z])[0-9]{3}\\.?[0-9]{3}\\.?[0-9]{3}-?[0-9]{2}(?![0-9A-Za-z])"; "[REMOVED]")
  | gsub("(?<![0-9A-Za-z])[A-Z]{3}-?[0-9][A-Z0-9][0-9]{2}(?![0-9A-Za-z])"; "[REMOVED]")
  | gsub("[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\\.[A-Za-z]{2,}"; "[REMOVED]");

walk(
  if type == "object" then
    if (has("key") and (.key | type == "string") and (.key | sensitive) and has("value")) then
      .value = "[REMOVED]" | .type = "string"
    else
      with_entries(
          if (.key | sensitive) then .value = "[REMOVED]"
          else .
          end
        )
    end
  elif type == "string" then cleanstr
  elif type == "number" then
    (tostring) as $s
    | if ($s | test("^[0-9]{11}$")) then "[REMOVED]" else . end
  else .
  end
)