package rdpbridge

// Extra deflate dictionaries for the shell operations (see Pack). Each primes the
// 32 KB window with words the messages of one kind repeat, most common last (the
// closest bytes cost the fewest bits to refer to). They must stay identical on both
// ends; append to them, never reorder, and change them only together with the
// helper and the host (a mismatch does not corrupt data, it only costs bytes, and
// a message packed with a flag the peer does not know is refused).

// dictPS: PowerShell scripts and parameters.
var dictPS = []byte("" +
	"Get-ChildItemGet-ContentGet-ItemPropertyGet-ProcessGet-ServiceGet-DateGet-CommandGet-Module" +
	"Invoke-RestMethodInvoke-WebRequestInvoke-SqlcmdGet-AzDataFactoryV2PipelineRunGet-AzDataFactoryV2ActivityRun" +
	"Get-AzDataFactoryV2PipelineGet-AzDataFactoryV2TriggerGet-AzResourceGroupGet-AzSubscriptionConnect-AzAccount" +
	"Test-PathTest-NetConnectionResolve-DnsNameSelect-String -Pattern Measure-Object -Sum -Average -Maximum" +
	"Sort-Object -Property -DescendingGroup-Object -Property Format-Table -AutoSize -WrapFormat-List -Property *" +
	"ConvertFrom-Json ConvertTo-Json -Compress -Depth 4 ConvertTo-Csv -NoTypeInformationOut-String -Width 240" +
	"Get-Content -Tail 50 -Wait -ErrorAction SilentlyContinue -ErrorAction Stop -WhatIf " +
	"$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'; $env:GOUI_P | ConvertFrom-Json" +
	"[System.Data.SqlClient.SqlConnection][datetime]::UtcNow.AddHours(-24)(Get-Date).AddDays(-1)" +
	"| Select-Object -First 10 | Select-Object Name, Status, Id | Where-Object { $_.Status -eq 'Running' }" +
	"| Where-Object { $_.Name -like '*' } | ForEach-Object { $_.Name } | Sort-Object Name | Select-Object -Property " +
	"foreach ($x in $items) { } if ($null -eq $r) { } try { } catch { } finally { } param([string]$Name) $P.")

// dictSQL: SELECT statements and parameters.
var dictSQL = []byte("" +
	"sys.databasessys.schemassys.objectssys.columnssys.indexessys.partitionssys.dm_exec_requestssys.dm_exec_sessions" +
	"INFORMATION_SCHEMA.TABLESINFORMATION_SCHEMA.COLUMNSTABLE_SCHEMATABLE_NAMECOLUMN_NAMEDATA_TYPEIS_NULLABLE" +
	"ORDINAL_POSITIONCHARACTER_MAXIMUM_LENGTHsys.tables t JOIN sys.schemas s ON s.schema_id = t.schema_id" +
	"LEFT JOIN INNER JOIN ON a.id = b.id GROUP BY HAVING COUNT(*) > 1 ORDER BY 1 DESC, 2" +
	"CAST( AS varchar(10))CAST( AS date)CONVERT(varchar(10), , 120)DATEADD(day, -1, GETUTCDATE())DATEDIFF(day, " +
	"ISNULL(COALESCE(CASE WHEN THEN ELSE END LIKE '%' IN ( ) BETWEEN AND  IS NOT NULL  IS NULL " +
	"MIN(MAX(SUM(AVG(DISTINCT ROW_NUMBER() OVER (PARTITION BY ORDER BY )) AS rn " +
	"WHERE created_at >= @p1 AND created_at < @p2 AND status = @p3 AND id = @p1 " +
	"SELECT COUNT(*) AS n FROM SELECT * FROM SELECT TOP 100 * FROM SELECT TOP (10) * FROM dbo. " +
	"WITH cte AS (SELECT ) SELECT FROM WHERE  AND  OR  NOT  ORDER BY  ASC  DESC ")

// dictAz: az requests and ADF replies (messages, errors, activity types).
var dictAz = []byte("" +
	"Microsoft.DataFactory/factoriesMicrosoft.Sql/serversMicrosoft.Storage/storageAccountsMicrosoft.Resources" +
	"pipelineNamerunIdrunStartrunEnddurationInMsactivityNameactivityTypeactivityRunStartactivityRunEnd" +
	"triggerNametriggerTypetriggerRunTimestamptriggeredPipelinesinvokedByparameterslastUpdatedmessagestatus" +
	"ScheduleTriggerTumblingWindowTriggerBlobEventsTriggerCustomEventsTriggerStartedStoppedDisabled" +
	"CopyExecutePipelineExecuteDataFlowLookupForEachIfConditionSwitchUntilWaitSetVariableAppendVariableGetMetadata" +
	"WebActivitySqlServerStoredProcedureDatabricksNotebookDatabricksSparkJarAzureFunctionActivityScriptDeleteValidation" +
	"AzureSqlTableAzureBlobStorageAzureDataLakeStorageAzureSqlDatabaseSqlServerAzureKeyVaultSelfHostedIntegrationRuntime" +
	"ErrorCode=UserErrorFailedFileOperation,'Type=Microsoft.DataTransfer.Common.Shared.HybridDeliveryException,Message=" +
	"Failure happened on 'Source' side. Failure happened on 'Sink' side. Operation on target failed: " +
	"ErrorCode=SqlOperationFailed Cannot open server  requested by the login. Login failed for user " +
	"The operation has timed out.Activity failed because an inner activity failed; Inner activity name: " +
	"A database operation failed with the following error: ErrorCode=UserErrorSqlBulkCopyInvalidColumnLength " +
	"Cancelling Queued InProgress Succeeded Failed Cancelled  az datafactory pipeline-run query-by-factory " +
	"datafactory pipeline listdatafactory activity-run query-by-pipeline-run --factory-name --resource-group ")
