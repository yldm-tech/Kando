$exe = $args[0]
$rest = @()
if ($args.Count -gt 1) { $rest = $args[1..($args.Count - 1)] }
$start = Get-Date
& $exe @rest
$code = $LASTEXITCODE
if ($code -ne 0) {
  [Console]::Error.WriteLine(("WRAP {0} exit=0x{1:x} after {2:n0}s" -f (Split-Path -Leaf $exe), $code, ((Get-Date) - $start).TotalSeconds))
  Get-WinEvent -FilterHashtable @{LogName='Application'; StartTime=$start} -ErrorAction SilentlyContinue | ? { $_.ProviderName -match 'Application Error|Windows Error Reporting' } | % { [Console]::Error.WriteLine("WRAP event " + $_.TimeCreated.ToString('HH:mm:ss') + ' ' + ($_.Message -replace '\s+',' ')) } 
}
exit $code
