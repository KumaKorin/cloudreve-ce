import KeyboardArrowDownIcon from "@mui/icons-material/KeyboardArrowDown";
import KeyboardArrowUpIcon from "@mui/icons-material/KeyboardArrowUp";
import {
  Box,
  Chip,
  Collapse,
  Container,
  FormControl,
  Grid,
  IconButton,
  InputLabel,
  Link,
  MenuItem,
  Paper,
  Select,
  Skeleton,
  Stack,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  Tooltip,
  Typography,
} from "@mui/material";
import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { getAdminDuplicateEntities, getStoragePolicyList } from "../../../api/api";
import {
  DuplicateEntitiesSummary,
  DuplicateEntityGroup,
  StoragePolicy,
} from "../../../api/dashboard";
import { useAppDispatch } from "../../../redux/hooks";
import { copyToClipboard, sizeToString } from "../../../util";
import { NoWrapTableCell, SecondaryButton, StyledTableContainerPaper } from "../../Common/StyledComponents";
import TimeBadge from "../../Common/TimeBadge";
import ArrowSync from "../../Icons/ArrowSync";
import PageContainer from "../../Pages/PageContainer";
import PageHeader from "../../Pages/PageHeader";
import TablePagination from "../Common/TablePagination";
import EntityDialog from "./EntityDialog/EntityDialog";

const SummaryCard = ({
  label,
  value,
  sub,
  loading,
}: {
  label: string;
  value: string | number;
  sub?: string;
  loading?: boolean;
}) => (
  <Paper variant="outlined" sx={{ p: 2, borderRadius: 2 }}>
    <Typography variant="caption" color="text.secondary">
      {label}
    </Typography>
    <Typography variant="h6" sx={{ mt: 0.5, fontWeight: 600 }}>
      {loading ? <Skeleton width={80} /> : value}
    </Typography>
    {sub && (
      <Typography variant="caption" color="text.secondary">
        {sub}
      </Typography>
    )}
  </Paper>
);

const DuplicateGroupRow = ({
  group,
  onOpenEntity,
}: {
  group: DuplicateEntityGroup;
  onOpenEntity: (id: number) => void;
}) => {
  const { t } = useTranslation("dashboard");
  const [open, setOpen] = useState(false);

  return (
    <>
      <TableRow hover sx={{ "& > *": { borderBottom: open ? "unset" : undefined } }}>
        <TableCell width={40} sx={{ pr: 0 }}>
          <IconButton size="small" onClick={() => setOpen((v) => !v)}>
            {open ? <KeyboardArrowUpIcon fontSize="small" /> : <KeyboardArrowDownIcon fontSize="small" />}
          </IconButton>
        </TableCell>
        <NoWrapTableCell>
          <Tooltip title={group.sha256}>
            <Link
              href="#"
              underline="hover"
              onClick={(e) => {
                e.preventDefault();
                copyToClipboard(group.sha256);
              }}
              sx={{ fontFamily: "monospace", fontSize: "0.8rem" }}
            >
              {`${group.sha256.slice(0, 14)}...${group.sha256.slice(-10)}`}
            </Link>
          </Tooltip>
        </NoWrapTableCell>
        <NoWrapTableCell>{group.policy_name || `#${group.storage_policy_id}`}</NoWrapTableCell>
        <NoWrapTableCell>{sizeToString(group.size)}</NoWrapTableCell>
        <NoWrapTableCell>
          <Chip size="small" label={`${group.count}x`} color={group.count >= 3 ? "warning" : "default"} />
        </NoWrapTableCell>
        <NoWrapTableCell>
          <Typography variant="body2" color="warning.main" fontWeight={600}>
            {sizeToString(group.reclaimable_size)}
          </Typography>
        </NoWrapTableCell>
      </TableRow>
      <TableRow>
        <TableCell colSpan={6} sx={{ py: 0, bgcolor: "action.hover" }}>
          <Collapse in={open} timeout="auto" unmountOnExit>
            <Box sx={{ py: 1.5, px: 2 }}>
              {group.sha1 && (
                <Typography variant="caption" color="text.secondary" display="block" sx={{ mb: 1, fontFamily: "monospace" }}>
                  SHA-1:{" "}
                  <Link
                    href="#"
                    underline="hover"
                    onClick={(e) => {
                      e.preventDefault();
                      copyToClipboard(group.sha1!);
                    }}
                  >
                    {group.sha1}
                  </Link>
                </Typography>
              )}
              <Table size="small">
                <TableHead>
                  <TableRow>
                    <NoWrapTableCell>{t("duplicates.entityId")}</NoWrapTableCell>
                    <NoWrapTableCell>{t("duplicates.sourcePath")}</NoWrapTableCell>
                    <NoWrapTableCell>{t("duplicates.refCount")}</NoWrapTableCell>
                    <NoWrapTableCell>{t("duplicates.linkedFiles")}</NoWrapTableCell>
                    <NoWrapTableCell>{t("duplicates.createdAt")}</NoWrapTableCell>
                  </TableRow>
                </TableHead>
                <TableBody>
                  {group.entities.map((ent) => (
                    <TableRow key={ent.id}>
                      <NoWrapTableCell>
                        <Link
                          href="#"
                          underline="hover"
                          onClick={(e) => {
                            e.preventDefault();
                            onOpenEntity(ent.id);
                          }}
                        >
                          #{ent.id}
                        </Link>
                      </NoWrapTableCell>
                      <TableCell sx={{ fontFamily: "monospace", fontSize: "0.75rem", wordBreak: "break-all" }}>
                        {ent.source}
                      </TableCell>
                      <NoWrapTableCell>{ent.reference_count}</NoWrapTableCell>
                      <TableCell>
                        <Stack direction="row" spacing={0.5} flexWrap="wrap" useFlexGap>
                          {ent.files.length === 0 ? (
                            <Typography variant="caption" color="text.secondary">
                              -
                            </Typography>
                          ) : (
                            ent.files.map((f) => (
                              <Chip
                                key={f.id}
                                size="small"
                                variant="outlined"
                                label={f.owner_email ? `${f.name} (${f.owner_email})` : f.name}
                              />
                            ))
                          )}
                        </Stack>
                      </TableCell>
                      <NoWrapTableCell>
                        <TimeBadge variant="caption" datetime={ent.created_at} />
                      </NoWrapTableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </Box>
          </Collapse>
        </TableCell>
      </TableRow>
    </>
  );
};

const DuplicateEntitySetting = () => {
  const { t } = useTranslation("dashboard");
  const dispatch = useAppDispatch();

  const [loading, setLoading] = useState(true);
  const [policies, setPolicies] = useState<StoragePolicy[]>([]);
  const [policyId, setPolicyId] = useState<number>(0);
  const [page, setPage] = useState<number>(1);
  const [pageSize, setPageSize] = useState<number>(20);
  const [summary, setSummary] = useState<DuplicateEntitiesSummary | null>(null);
  const [groups, setGroups] = useState<DuplicateEntityGroup[]>([]);
  const [totalGroups, setTotalGroups] = useState<number>(0);
  const [entityDialogId, setEntityDialogId] = useState<number>(0);
  const [entityDialogOpen, setEntityDialogOpen] = useState<boolean>(false);

  useEffect(() => {
    dispatch(getStoragePolicyList({ page: 1, page_size: 100, order_by: "id", order_direction: "asc" }))
      .then((res) => setPolicies(res.policies ?? []))
      .catch(() => {});
  }, [dispatch]);

  const fetchDuplicates = useCallback(() => {
    setLoading(true);
    dispatch(
      getAdminDuplicateEntities({
        policy_id: policyId > 0 ? policyId : undefined,
        page: page - 1,
        page_size: pageSize,
      }),
    )
      .then((res) => {
        setSummary(res.summary);
        setGroups(res.groups ?? []);
        setTotalGroups(res.pagination?.total_items ?? 0);
      })
      .finally(() => setLoading(false));
  }, [dispatch, policyId, page, pageSize]);

  useEffect(() => {
    fetchDuplicates();
  }, [fetchDuplicates]);

  return (
    <PageContainer>
      <Container maxWidth="xl">
        <PageHeader title={t("nav.duplicates")} />
        <Grid container spacing={2} sx={{ mb: 2 }}>
          <Grid item xs={6} md={3}>
            <SummaryCard
              label={t("duplicates.reclaimableSpace")}
              value={sizeToString(summary?.reclaimable_size ?? 0)}
              loading={loading && !summary}
            />
          </Grid>
          <Grid item xs={6} md={3}>
            <SummaryCard
              label={t("duplicates.totalGroups")}
              value={summary?.total_groups ?? 0}
              sub={t("duplicates.redundantCount", { count: summary?.total_redundant_entities ?? 0 })}
              loading={loading && !summary}
            />
          </Grid>
          <Grid item xs={6} md={3}>
            <SummaryCard
              label={t("duplicates.hashedEntities")}
              value={summary?.hashed_entities ?? 0}
              loading={loading && !summary}
            />
          </Grid>
          <Grid item xs={6} md={3}>
            <SummaryCard
              label={t("duplicates.unhashedEntities")}
              value={summary?.unhashed_entities ?? 0}
              sub={
                summary?.encrypted_entities
                  ? t("duplicates.encryptedSkipped", { count: summary.encrypted_entities })
                  : undefined
              }
              loading={loading && !summary}
            />
          </Grid>
        </Grid>

        <Stack direction="row" spacing={1.5} alignItems="center" sx={{ mb: 2 }}>
          <FormControl size="small" sx={{ minWidth: 200 }}>
            <InputLabel>{t("duplicates.storagePolicy")}</InputLabel>
            <Select
              label={t("duplicates.storagePolicy")}
              value={policyId}
              onChange={(e) => {
                setPolicyId(Number(e.target.value));
                setPage(1);
              }}
            >
              <MenuItem value={0}>{t("duplicates.allPolicies")}</MenuItem>
              {policies.map((p) => (
                <MenuItem key={p.id} value={p.id}>
                  {p.name}
                </MenuItem>
              ))}
            </Select>
          </FormControl>
          <SecondaryButton
            onClick={fetchDuplicates}
            disabled={loading}
            variant="contained"
            startIcon={<ArrowSync />}
          >
            {t("node.refresh")}
          </SecondaryButton>
        </Stack>

        <TableContainer component={StyledTableContainerPaper}>
          <Table size="small">
            <TableHead>
              <TableRow>
                <TableCell width={40} />
                <NoWrapTableCell>SHA-256</NoWrapTableCell>
                <NoWrapTableCell>{t("duplicates.storagePolicy")}</NoWrapTableCell>
                <NoWrapTableCell>{t("duplicates.singleSize")}</NoWrapTableCell>
                <NoWrapTableCell>{t("duplicates.copies")}</NoWrapTableCell>
                <NoWrapTableCell>{t("duplicates.reclaimableSpace")}</NoWrapTableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {!loading && groups.length === 0 && (
                <TableRow>
                  <TableCell colSpan={6} align="center" sx={{ py: 4 }}>
                    <Typography variant="body2" color="text.secondary">
                      {t("duplicates.empty")}
                    </Typography>
                  </TableCell>
                </TableRow>
              )}
              {loading &&
                Array.from(Array(5)).map((_, idx) => (
                  <TableRow key={`sk-${idx}`}>
                    <TableCell colSpan={6}>
                      <Skeleton variant="text" height={28} />
                    </TableCell>
                  </TableRow>
                ))}
              {!loading &&
                groups.map((g) => (
                  <DuplicateGroupRow
                    key={`${g.storage_policy_id}-${g.sha256}`}
                    group={g}
                    onOpenEntity={(id) => {
                      setEntityDialogId(id);
                      setEntityDialogOpen(true);
                    }}
                  />
                ))}
            </TableBody>
          </Table>
        </TableContainer>

        {totalGroups > 0 && (
          <Box sx={{ mt: 1 }}>
            <TablePagination
              totalItems={totalGroups}
              count={Math.max(1, Math.ceil(totalGroups / pageSize))}
              page={page}
              rowsPerPage={pageSize}
              rowsPerPageOptions={[10, 20, 50, 100]}
              onChange={(_e, newPage) => setPage(newPage)}
              onRowsPerPageChange={(newSize) => {
                setPageSize(newSize);
                setPage(1);
              }}
            />
          </Box>
        )}

        <EntityDialog
          open={entityDialogOpen}
          onClose={() => setEntityDialogOpen(false)}
          entityID={entityDialogId}
        />
      </Container>
    </PageContainer>
  );
};

export default DuplicateEntitySetting;
